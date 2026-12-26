package dev.aura.mobile

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ClipboardManager
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.projection.MediaProjectionManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Environment
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.provider.Settings
import android.view.WindowManager
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.core.splashscreen.SplashScreen.Companion.installSplashScreen
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.lifecycleScope
import dev.aura.mobile.android.AndroidAppLock
import dev.aura.mobile.android.AndroidCrashReporter
import dev.aura.mobile.android.AndroidPushNotifications
import dev.aura.mobile.android.AndroidQrScannerView
import dev.aura.mobile.android.AndroidTalkCameraPreview
import dev.aura.mobile.android.AuraScreenShareService
import dev.aura.mobile.crypto.isSupportedAuraQrUri
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.ui.screens.AuraAppRoot
import dev.aura.mobile.ui.screens.AuraAppRootCallbacks
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.SharedFileInput
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import java.io.ByteArrayOutputStream
import java.io.File

class MainActivity : FragmentActivity(), ActivityHostHandle {
    override val fragmentActivity: FragmentActivity
        get() = this

    @Volatile
    private var resumedForeground: Boolean = false

    override val isActivityForeground: Boolean
        get() = resumedForeground

    @Volatile
    private var pendingMediaProjectionDeferred: CompletableDeferred<Pair<Int, Intent>?>? = null

    private lateinit var container: AuraAppContainer
    private var requestedMicPermissionThisVisit: Boolean = false
    private var pendingCameraFile: File? = null

    private val mediaProjectionLauncher =
        registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
            val deferred = pendingMediaProjectionDeferred
            pendingMediaProjectionDeferred = null
            val data = result.data
            if (result.resultCode == RESULT_OK && data != null) {
                deferred?.complete(result.resultCode to data)
            } else {
                deferred?.complete(null)
            }
        }

    override suspend fun requestMediaProjectionConsent(): Pair<Int, Intent>? {
        val pm = getSystemService(MEDIA_PROJECTION_SERVICE) as? MediaProjectionManager ?: return null
        val deferred = CompletableDeferred<Pair<Int, Intent>?>()
        pendingMediaProjectionDeferred?.complete(null)
        pendingMediaProjectionDeferred = deferred
        withContext(Dispatchers.Main) {
            mediaProjectionLauncher.launch(pm.createScreenCaptureIntent())
        }
        return withTimeoutOrNull(30_000L) { deferred.await() }
    }

    private val pickPhotoLauncher =
        registerForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri: Uri? ->
            if (uri != null) {
                readAndUploadAttachment(uri)
            }
        }

    private val openDocumentLauncher =
        registerForActivityResult(ActivityResultContracts.OpenDocument()) { uri: Uri? ->
            if (uri != null) {
                readAndUploadAttachment(uri)
            }
        }

    private val takePictureLauncher =
        registerForActivityResult(ActivityResultContracts.TakePicture()) { captured ->
            val file = pendingCameraFile
            pendingCameraFile = null
            if (!captured || file == null) {
                runCatching { file?.delete() }
                return@registerForActivityResult
            }
            readAndUploadCameraFile(file)
        }

    private val cameraPermissionLauncher =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
            if (granted) {
                launchCameraCapture()
            } else {
                container.controller.showToast("Camera permission required to take photos")
            }
        }

    private val notificationPermissionLauncher =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
            container.controller.onNotificationPermissionResult(granted)
        }

    private val nodePermissionLauncher =
        registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { _ ->
            container.controller.refreshNodePermissions()
        }

    private val audioPermissionLauncher =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
            container.controller.onMicPermissionChanged(granted)
            if (granted) {
                val st = container.controller.state.value
                container.talkAudioCoordinator?.sync(st.route, st.talk, st.talkPreferences, hasMicPermission = true)
            } else {
                container.controller.showToast("Microphone permission required for Talk Mode")
            }
        }

    private val talkCameraPermissionLauncher =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
            container.controller.onCameraPermissionChanged(granted)
            if (granted) {
                container.controller.toggleTalkCamera()
            } else {
                container.controller.showToast("Camera permission required for live vision")
            }
        }

    private val screenShareLauncher =
        registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
            val data = result.data
            if (result.resultCode == RESULT_OK && data != null) {
                AuraScreenShareService.onFrameCallback = { bytes, w, h, flags ->
                    container.controller.onTalkVideoFrameCaptured(bytes, w, h, flags)
                }
                AuraScreenShareService.onStoppedCallback = {
                    container.controller.stopTalkVision()
                }
                val startIntent = Intent(this, AuraScreenShareService::class.java).apply {
                    action = AuraScreenShareService.ACTION_START
                    putExtra(AuraScreenShareService.EXTRA_RESULT_CODE, result.resultCode)
                    putExtra(AuraScreenShareService.EXTRA_RESULT_DATA, data)
                }
                ContextCompat.startForegroundService(this, startIntent)
                container.controller.startTalkScreenShare()
            } else {
                container.controller.showToast("Screen share cancelled")
            }
        }

    override fun onCreate(savedInstanceState: Bundle?) {
        val splashScreen = installSplashScreen()
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()

        container = (application as AuraApplication).container
        splashScreen.setKeepOnScreenCondition {
            container.controller.state.value.route == AppRoute.LOADING
        }
        container.attachActivity(this)

        val pairUri = if (savedInstanceState == null) extractPairUri(intent) else null
        container.controller.ensureStarted(deepLinkPairUri = pairUri)
        if (savedInstanceState == null) {
            dispatchNotificationDeepLink(intent)
            dispatchIncomingShareIntent(intent)
        }
        val previousCrash = AndroidCrashReporter.readLastCrash(applicationContext)
        val appVersion = resolveAppVersion()

        setContent {
            AuraAppRoot(
                controller = container.controller,
                appVersion = appVersion,
                initialCrashReport = previousCrash,
                callbacks = AuraAppRootCallbacks(
                    qrScannerSlot = { onScanned, onClose ->
                        AndroidQrScannerView(
                            onScanned = onScanned,
                            onNonAuraQr = {
                                if (container.controller.state.value.route == AppRoute.ONBOARDING) {
                                    container.controller.reportNonAuraQrCode()
                                } else {
                                    container.controller.showToast("This isn't an Aura code", isError = true)
                                }
                            },
                            onPermissionDenied = if (container.controller.state.value.route == AppRoute.ONBOARDING) {
                                { container.controller.setPairingCameraDenied() }
                            } else {
                                null
                            },
                            onPermissionGranted = {
                                container.controller.clearPairingCameraDenied()
                            },
                            onClose = onClose,
                        )
                    },
                    onTakePhoto = { requestCameraAndCapture() },
                    onPickPhoto = {
                        pickPhotoLauncher.launch(
                            PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                        )
                    },
                    onPickFile = { openDocumentLauncher.launch(arrayOf("*/*")) },
                    onCopyText = { text -> copyToClipboard(text) },
                    onShareText = { text -> sharePlainText(text) },
                    onSaveAttachment = { file ->
                        container.controller.downloadAttachmentForAction(file) { ref, bytes ->
                            saveAttachmentToDownloads(ref, bytes)
                        }
                    },
                    onOpenAttachment = { file ->
                        container.controller.downloadAttachmentForAction(file) { ref, bytes ->
                            openOrShareAttachment(ref, bytes, shareOnly = false)
                        }
                    },
                    onShareAttachment = { file ->
                        container.controller.downloadAttachmentForAction(file) { ref, bytes ->
                            openOrShareAttachment(ref, bytes, shareOnly = true)
                        }
                    },
                    onRequestPushPermission = { requestNotificationsPermissionIfNeeded() },
                    onUnlockAppBiometric = {
                        AndroidAppLock.authenticate(
                            activity = this,
                            onUnlocked = { container.controller.unlockAppLock() },
                            onError = { msg -> container.controller.showToast(msg) },
                        )
                    },
                    onStopVoicePlayback = { container.talkAudioCoordinator?.stopPlaybackImmediately() },
                    onTalkStateChanged = { route, talk, prefs ->
                        updateKeepScreenOn(route == AppRoute.VOICE)
                        syncTalkAudio(route, talk, prefs)
                    },
                    onRequestMicPermission = {
                        audioPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
                    },
                    onRequestNodePermission = { capabilityId ->
                        requestNodeCapabilityPermission(capabilityId)
                    },
                    onRequestTalkCameraPermission = {
                        val granted = ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED
                        container.controller.onCameraPermissionChanged(granted)
                        if (granted) {
                            container.controller.toggleTalkCamera()
                        } else {
                            talkCameraPermissionLauncher.launch(Manifest.permission.CAMERA)
                        }
                    },
                    onRequestTalkScreenShare = {
                        val mgr = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as? MediaProjectionManager
                        if (mgr != null) {
                            screenShareLauncher.launch(mgr.createScreenCaptureIntent())
                        }
                    },
                    onStopTalkScreenShare = {
                        stopService(Intent(this, AuraScreenShareService::class.java))
                        AuraScreenShareService.onFrameCallback = null
                        AuraScreenShareService.onStoppedCallback = null
                    },
                    talkCameraPreviewSlot = { useFront, onFrame ->
                        AndroidTalkCameraPreview(
                            useFrontCamera = useFront,
                            onFrameEncoded = onFrame,
                        )
                    },
                    onOpenAppSettings = { openAppSettings() },
                    onOpenExternalUrl = { rawUrl ->
                        val parsed = runCatching { Uri.parse(rawUrl) }.getOrNull()
                        if (parsed != null && (parsed.scheme == "https" || parsed.scheme == "http")) {
                            runCatching {
                                startActivity(Intent(Intent.ACTION_VIEW, parsed))
                            }
                        }
                    },
                    onDismissCrashReport = { AndroidCrashReporter.clearLastCrash(applicationContext) },
                ),
            )
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        val pairUri = extractPairUri(intent)
        if (!pairUri.isNullOrBlank()) {
            container.controller.handleAuraUri(pairUri)
        }
        dispatchNotificationDeepLink(intent)
        dispatchIncomingShareIntent(intent)
    }

    override fun onStart() {
        super.onStart()
        container.attachActivity(this)
        container.onAppForegrounded()
        val st = container.controller.state.value
        updateKeepScreenOn(st.route == AppRoute.VOICE)
        if (st.route == AppRoute.VOICE && st.talk.active) {
            syncTalkAudio(st.route, st.talk, st.talkPreferences)
        }
    }

    override fun onResume() {
        super.onResume()
        resumedForeground = true
        container.controller.refreshNodePermissions()
        if (ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
            container.controller.clearPairingCameraDenied()
        }
    }

    override fun onPause() {
        resumedForeground = false
        super.onPause()
    }

    private fun requestNodeCapabilityPermission(capabilityId: String) {
        when (capabilityId) {
            "camera.capture" -> nodePermissionLauncher.launch(arrayOf(Manifest.permission.CAMERA))
            "location.current", "location.places" -> nodePermissionLauncher.launch(
                arrayOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION),
            )
            "contacts.search" -> nodePermissionLauncher.launch(arrayOf(Manifest.permission.READ_CONTACTS))
            "calendar.read" -> nodePermissionLauncher.launch(arrayOf(Manifest.permission.READ_CALENDAR))
            "calendar.write" -> nodePermissionLauncher.launch(
                arrayOf(Manifest.permission.READ_CALENDAR, Manifest.permission.WRITE_CALENDAR),
            )
            "messages.search" -> if (BuildConfig.SUPPORTS_RESTRICTED_TELEPHONY) {
                nodePermissionLauncher.launch(arrayOf(Manifest.permission.READ_SMS))
            }
            "messages.send" -> if (BuildConfig.SUPPORTS_RESTRICTED_TELEPHONY) {
                nodePermissionLauncher.launch(arrayOf(Manifest.permission.SEND_SMS))
            }
            "calls.search" -> if (BuildConfig.SUPPORTS_RESTRICTED_TELEPHONY) {
                nodePermissionLauncher.launch(arrayOf(Manifest.permission.READ_CALL_LOG))
            }
            "notifications.relay" -> {
                runCatching {
                    startActivity(Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS))
                }.onFailure { openAppSettings() }
            }
            else -> openAppSettings()
        }
    }

    override fun onStop() {
        resumedForeground = false
        if (isChangingConfigurations) {
            container.flushCursorOnConfigurationChange()
        } else {
            container.onAppBackgrounded()
        }
        super.onStop()
    }

    override fun onDestroy() {
        window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        stopService(Intent(this, AuraScreenShareService::class.java))
        AuraScreenShareService.onFrameCallback = null
        AuraScreenShareService.onStoppedCallback = null
        container.detachActivity(this)
        super.onDestroy()
    }

    private fun updateKeepScreenOn(keepOn: Boolean) {
        if (keepOn) {
            window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        } else {
            window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        }
    }

    private fun resolveAppVersion(): String = runCatching {
        val info = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            packageManager.getPackageInfo(packageName, PackageManager.PackageInfoFlags.of(0))
        } else {
            @Suppress("DEPRECATION")
            packageManager.getPackageInfo(packageName, 0)
        }
        info.versionName?.takeIf { it.isNotBlank() } ?: "0.2.0"
    }.getOrDefault("0.2.0")

    private fun extractPairUri(intent: Intent?): String? {
        val data = intent?.dataString ?: return null
        return if (isSupportedAuraQrUri(data)) data else null
    }

    private fun dispatchNotificationDeepLink(intent: Intent?) {
        val eventType = intent?.getStringExtra(AndroidPushNotifications.EXTRA_EVENT_TYPE) ?: return
        val refId = intent.getStringExtra(AndroidPushNotifications.EXTRA_REF_ID).orEmpty()
        container.controller.handleDeepLink(eventType, refId)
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
            if (granted) {
                container.controller.onNotificationPermissionResult(true)
            } else {
                notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
        } else {
            container.controller.onNotificationPermissionResult(
                AndroidPushNotifications.hasNotificationPermission(this),
            )
        }
    }

    private fun syncTalkAudio(route: AppRoute, talk: TalkSessionState, prefs: TalkPreferences) {
        val coordinator = container.talkAudioCoordinator ?: return
        if (route != AppRoute.VOICE || !talk.active) {
            requestedMicPermissionThisVisit = false
            coordinator.sync(route, talk, prefs, hasMicPermission = false)
            return
        }
        val granted = ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO) ==
            PackageManager.PERMISSION_GRANTED
        coordinator.sync(route, talk, prefs, hasMicPermission = granted)
        if (!granted && !requestedMicPermissionThisVisit) {
            requestedMicPermissionThisVisit = true
            audioPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
        }
    }

    private fun readAndUploadAttachment(uri: Uri) {
        lifecycleScope.launch {
            val result = withContext(Dispatchers.IO) {
                runCatching { readSharedFileFromUri(uri) }
            }
            result.onSuccess { shared ->
                container.controller.uploadAttachment(shared.filename, shared.mimeType, shared.bytes)
            }.onFailure { err ->
                container.controller.showToast(err.message ?: "Failed to read attachment")
            }
        }
    }

    private fun readSharedFileFromUri(uri: Uri): SharedFileInput {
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
        return SharedFileInput(filename = name, mimeType = mime, bytes = out.toByteArray())
    }

    private fun requestCameraAndCapture() {
        val granted = ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) ==
            PackageManager.PERMISSION_GRANTED
        if (granted) {
            launchCameraCapture()
        } else {
            cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
        }
    }

    private fun launchCameraCapture() {
        val dir = File(cacheDir, "camera")
        if (!dir.exists()) dir.mkdirs()
        val file = File(dir, "capture_${System.currentTimeMillis()}.jpg")
        val uri = runCatching {
            FileProvider.getUriForFile(this, "$packageName.fileprovider", file)
        }.getOrNull()
        if (uri == null) {
            container.controller.showToast("Unable to prepare camera capture")
            return
        }
        pendingCameraFile = file
        runCatching { takePictureLauncher.launch(uri) }.onFailure {
            pendingCameraFile = null
            runCatching { file.delete() }
            container.controller.showToast("Unable to open camera")
        }
    }

    private fun readAndUploadCameraFile(file: File) {
        lifecycleScope.launch {
            val result = withContext(Dispatchers.IO) {
                try {
                    runCatching {
                        val bytes = file.readBytes()
                        if (bytes.isEmpty()) {
                            throw IllegalArgumentException("Captured photo is empty")
                        }
                        if (bytes.size > AuraApiClient.MAX_ATTACHMENT_BYTES) {
                            throw IllegalArgumentException("Photo exceeds 25 MiB limit")
                        }
                        SharedFileInput(
                            filename = file.name,
                            mimeType = "image/jpeg",
                            bytes = bytes,
                        )
                    }
                } finally {
                    runCatching { file.delete() }
                }
            }
            result.onSuccess { shared ->
                container.controller.uploadAttachment(shared.filename, shared.mimeType, shared.bytes)
            }.onFailure { err ->
                container.controller.showToast(err.message ?: "Failed to read captured photo")
            }
        }
    }

    private fun dispatchIncomingShareIntent(intent: Intent?) {
        val action = intent?.action ?: return
        if (action != Intent.ACTION_SEND && action != Intent.ACTION_SEND_MULTIPLE) return
        val sharedText = intent.getStringExtra(Intent.EXTRA_TEXT)?.trim()?.takeIf { it.isNotEmpty() }
        val streamUris = extractSharedUris(intent, action)
        if (sharedText == null && streamUris.isEmpty()) return
        if (streamUris.isEmpty()) {
            container.controller.handleIncomingShare(text = sharedText)
            return
        }
        lifecycleScope.launch {
            val files = withContext(Dispatchers.IO) {
                streamUris.mapNotNull { uri ->
                    runCatching { readSharedFileFromUri(uri) }.getOrNull()
                }
            }
            if (sharedText != null || files.isNotEmpty()) {
                container.controller.handleIncomingShare(text = sharedText, files = files)
            } else {
                container.controller.showToast("Unable to read shared attachment")
            }
        }
    }

    private fun extractSharedUris(intent: Intent, action: String): List<Uri> {
        return if (action == Intent.ACTION_SEND) {
            val single = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
            } else {
                @Suppress("DEPRECATION")
                intent.getParcelableExtra(Intent.EXTRA_STREAM) as? Uri
            }
            listOfNotNull(single)
        } else {
            val list = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java)
            } else {
                @Suppress("DEPRECATION")
                intent.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM)
            }
            list.orEmpty()
        }
    }

    private fun openAppSettings() {
        val settingsIntent = Intent(
            Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
            Uri.fromParts("package", packageName, null),
        )
        runCatching { startActivity(settingsIntent) }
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
                container.controller.showToast(message)
            }.onFailure { err ->
                container.controller.showToast(err.message ?: "Failed to save $displayName")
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
                container.controller.showToast(err.message ?: "Failed to open $safeName")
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
