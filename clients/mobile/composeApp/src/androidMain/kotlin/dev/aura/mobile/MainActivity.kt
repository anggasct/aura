package dev.aura.mobile

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ClipboardManager
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Environment
import android.provider.MediaStore
import android.provider.OpenableColumns
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.lifecycleScope
import dev.aura.mobile.android.AndroidAppLock
import dev.aura.mobile.android.AndroidCrashReporter
import dev.aura.mobile.android.AndroidDeviceSpeechSynthesizer
import dev.aura.mobile.android.AndroidOnDeviceSpeechRecognizer
import dev.aura.mobile.android.AndroidPushNotifications
import dev.aura.mobile.android.AndroidQrScannerView
import dev.aura.mobile.android.AndroidTalkAudioCoordinator
import dev.aura.mobile.android.AndroidVoicePlayer
import dev.aura.mobile.android.AndroidVoiceRecorder
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.security.AndroidHardwareKeyStore
import dev.aura.mobile.security.AndroidSecureCredentialStore
import dev.aura.mobile.storage.AndroidEncryptedLocalStore
import dev.aura.mobile.ui.screens.AuraAppRoot
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream
import java.io.File

class MainActivity : FragmentActivity() {
    private lateinit var controller: AuraAppController
    private lateinit var apiClient: AuraApiClient
    private lateinit var realtimeClient: AuraRealtimeClient
    private lateinit var voiceRecorder: AndroidVoiceRecorder
    private lateinit var voicePlayer: AndroidVoicePlayer
    private lateinit var onDeviceSpeechRecognizer: AndroidOnDeviceSpeechRecognizer
    private lateinit var deviceSpeechSynthesizer: AndroidDeviceSpeechSynthesizer
    private lateinit var talkAudioCoordinator: AndroidTalkAudioCoordinator
    private var requestedMicPermissionThisVisit: Boolean = false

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
            controller.onMicPermissionChanged(granted)
            if (granted) {
                val st = controller.state.value
                talkAudioCoordinator.sync(st.route, st.talk, st.talkPreferences, hasMicPermission = true)
            } else {
                controller.showToast("Microphone permission required for Talk Mode")
            }
        }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        AndroidPushNotifications.ensureChannels(applicationContext)

        val credentialStore = AndroidSecureCredentialStore(applicationContext)
        val localStore = AndroidEncryptedLocalStore(applicationContext, credentialStore)
        val hardwareKeyStore = AndroidHardwareKeyStore { this }

        lateinit var appController: AuraAppController
        voicePlayer = AndroidVoicePlayer(
            onPlaybackRms = { rms -> appController.onPlaybackRmsUpdated(rms) },
        )
        onDeviceSpeechRecognizer = AndroidOnDeviceSpeechRecognizer(applicationContext)
        deviceSpeechSynthesizer = AndroidDeviceSpeechSynthesizer(applicationContext)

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
            onStopAudioPlayback = { voicePlayer.stopAndFlush() },
            deviceSpeechSynthesizer = deviceSpeechSynthesizer,
        )
        controller = appController
        voiceRecorder = AndroidVoiceRecorder(
            context = applicationContext,
            scope = lifecycleScope,
            onPcmChunk = { seq, bytes, eou -> controller.sendPcmAudioChunk(seq, bytes, eou) },
            onMicRms = { rms -> controller.onMicRmsUpdated(rms) },
            onBargeInDetected = { talkAudioCoordinator.onVadBargeInDetected() },
            isPlaybackActive = { controller.state.value.talk.isSpeaking },
            isBargeInEnabled = { controller.state.value.talkPreferences.bargeInEnabled },
        )
        talkAudioCoordinator = AndroidTalkAudioCoordinator(
            controller = controller,
            recorder = voiceRecorder,
            player = voicePlayer,
            speechRecognizer = onDeviceSpeechRecognizer,
            speechSynthesizer = deviceSpeechSynthesizer,
        )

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
                onSaveAttachment = { file ->
                    controller.downloadAttachmentForAction(file) { ref, bytes ->
                        saveAttachmentToDownloads(ref, bytes)
                    }
                },
                onOpenAttachment = { file ->
                    controller.downloadAttachmentForAction(file) { ref, bytes ->
                        openOrShareAttachment(ref, bytes, shareOnly = false)
                    }
                },
                onShareAttachment = { file ->
                    controller.downloadAttachmentForAction(file) { ref, bytes ->
                        openOrShareAttachment(ref, bytes, shareOnly = true)
                    }
                },
                onRequestPushPermission = { requestNotificationsPermissionIfNeeded() },
                onUnlockAppBiometric = {
                    AndroidAppLock.authenticate(
                        activity = this,
                        onUnlocked = { controller.unlockAppLock() },
                        onError = { msg -> controller.showToast(msg) },
                    )
                },
                onStopVoicePlayback = { talkAudioCoordinator.stopPlaybackImmediately() },
                onTalkStateChanged = { route, talk, prefs ->
                    syncTalkAudio(route, talk, prefs)
                },
                onRequestMicPermission = {
                    audioPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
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

    override fun onStart() {
        super.onStart()
        if (::talkAudioCoordinator.isInitialized) {
            val st = controller.state.value
            if (st.route == AppRoute.VOICE && st.talk.active) {
                syncTalkAudio(st.route, st.talk, st.talkPreferences)
            }
        }
    }

    override fun onStop() {
        if (::talkAudioCoordinator.isInitialized) {
            // Foreground-only capture guarantee: never keep microphone open while app is backgrounded.
            talkAudioCoordinator.stopAllAudio(stopPlayback = false)
        }
        super.onStop()
    }

    override fun onDestroy() {
        if (::talkAudioCoordinator.isInitialized) {
            talkAudioCoordinator.release()
        } else {
            voiceRecorder.stop()
            voicePlayer.release()
        }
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

    private fun syncTalkAudio(route: AppRoute, talk: TalkSessionState, prefs: TalkPreferences) {
        if (route != AppRoute.VOICE || !talk.active) {
            requestedMicPermissionThisVisit = false
            talkAudioCoordinator.sync(route, talk, prefs, hasMicPermission = false)
            return
        }
        val granted = ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO) ==
            PackageManager.PERMISSION_GRANTED
        talkAudioCoordinator.sync(route, talk, prefs, hasMicPermission = granted)
        if (!granted && !requestedMicPermissionThisVisit) {
            requestedMicPermissionThisVisit = true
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

    private fun saveAttachmentToDownloads(file: FileAttachmentRef, bytes: ByteArray) {
        lifecycleScope.launch {
            val safeName = sanitizeFilename(file.filename, file.artifactId)
            val displayName = file.filename.trim().ifBlank { safeName }
            val mime = file.mediaType.substringBefore(';').trim().ifBlank { "application/octet-stream" }
            val result = withContext(Dispatchers.IO) {
                runCatching {
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                        val values = ContentValues().apply {
                            put(MediaStore.MediaColumns.DISPLAY_NAME, safeName)
                            put(MediaStore.MediaColumns.MIME_TYPE, mime)
                            put(MediaStore.MediaColumns.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS)
                            put(MediaStore.MediaColumns.IS_PENDING, 1)
                        }
                        val uri = contentResolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                            ?: throw IllegalStateException("Unable to create file in Downloads")
                        try {
                            contentResolver.openOutputStream(uri)?.use { out ->
                                out.write(bytes)
                                out.flush()
                            } ?: throw IllegalStateException("Unable to write file to Downloads")
                            val ready = ContentValues().apply {
                                put(MediaStore.MediaColumns.IS_PENDING, 0)
                            }
                            contentResolver.update(uri, ready, null, null)
                        } catch (e: Exception) {
                            contentResolver.delete(uri, null, null)
                            throw e
                        }
                        "Saved $displayName to Downloads"
                    } else {
                        val dir = getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS) ?: cacheDir
                        if (!dir.exists()) dir.mkdirs()
                        val target = resolveUniqueFile(dir, safeName)
                        target.writeBytes(bytes)
                        "Saved $displayName to ${target.absolutePath}"
                    }
                }
            }
            result.onSuccess { message ->
                controller.showToast(message)
            }.onFailure { err ->
                controller.showToast(err.message ?: "Failed to save $displayName")
            }
        }
    }

    private fun openOrShareAttachment(file: FileAttachmentRef, bytes: ByteArray, shareOnly: Boolean) {
        lifecycleScope.launch {
            val safeName = sanitizeFilename(file.filename, file.artifactId)
            val mime = file.mediaType.substringBefore(';').trim().ifBlank { "application/octet-stream" }
            val prepared = withContext(Dispatchers.IO) {
                runCatching {
                    val dir = File(cacheDir, "attachments")
                    if (!dir.exists()) dir.mkdirs()
                    val target = File(dir, safeName)
                    target.writeBytes(bytes)
                    FileProvider.getUriForFile(this@MainActivity, "$packageName.fileprovider", target)
                }
            }
            prepared.onSuccess { uri ->
                if (shareOnly) {
                    launchAttachmentShareSheet(uri, mime, safeName)
                } else {
                    val viewIntent = Intent(Intent.ACTION_VIEW).apply {
                        setDataAndType(uri, mime)
                        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                    }
                    try {
                        startActivity(viewIntent)
                    } catch (_: ActivityNotFoundException) {
                        launchAttachmentShareSheet(uri, mime, safeName)
                    }
                }
            }.onFailure { err ->
                controller.showToast(err.message ?: "Failed to open $safeName")
            }
        }
    }

    private fun launchAttachmentShareSheet(uri: Uri, mime: String, filename: String) {
        val sendIntent = Intent(Intent.ACTION_SEND).apply {
            type = mime
            putExtra(Intent.EXTRA_STREAM, uri)
            putExtra(Intent.EXTRA_TITLE, filename)
            clipData = ClipData.newUri(contentResolver, filename, uri)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        val chooser = Intent.createChooser(sendIntent, "Share $filename").apply {
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        startActivity(chooser)
    }

    private fun sanitizeFilename(raw: String, fallbackId: String): String {
        val base = raw.substringAfterLast('/').substringAfterLast('\\').trim()
        val cleaned = base.replace(Regex("[\\x00-\\x1F:*?\"<>|]"), "_").trim('.')
        return cleaned.ifBlank { "attachment_${fallbackId.take(12).ifBlank { "file" }}" }.take(120)
    }

    private fun resolveUniqueFile(dir: File, filename: String): File {
        var candidate = File(dir, filename)
        if (!candidate.exists()) return candidate
        val dot = filename.lastIndexOf('.')
        val stem = if (dot > 0) filename.substring(0, dot) else filename
        val ext = if (dot > 0) filename.substring(dot) else ""
        var counter = 1
        while (candidate.exists()) {
            candidate = File(dir, "$stem ($counter)$ext")
            counter++
        }
        return candidate
    }
}
