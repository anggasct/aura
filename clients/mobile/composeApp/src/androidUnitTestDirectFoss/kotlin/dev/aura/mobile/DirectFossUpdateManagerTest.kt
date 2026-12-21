package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.update.ApkArchiveMetadata
import dev.aura.mobile.update.ApkInstallLauncher
import dev.aura.mobile.update.ApkSigningInspector
import dev.aura.mobile.update.AppUpdateInfo
import dev.aura.mobile.update.AppUpdatePhase
import dev.aura.mobile.update.AppUpdateProgress
import dev.aura.mobile.update.AppUpdateResult
import dev.aura.mobile.update.DirectFossUpdateManager
import dev.aura.mobile.update.UpdateError
import dev.aura.mobile.update.UpdateHttpResponse
import dev.aura.mobile.update.UpdateHttpTransport
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.HttpStatusCode
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import java.io.ByteArrayInputStream
import java.io.File
import java.nio.file.Files
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class DirectFossUpdateManagerTest {

    private val validCertSha256 = "a".repeat(64)
    private val wrongCertSha256 = "b".repeat(64)
    private val sampleApkBytes = "PK\u0003\u0004mock-signed-aura-directfoss-apk-payload".encodeToByteArray()
    private val sampleApkSha256 = DirectFossUpdateManager.sha256Hex(sampleApkBytes)
    private val sampleTag = "v0.2.0"
    private val sampleFilename = "aura-mobile-directFoss.apk"
    private val sampleApkUrl = "https://github.com/anggasct/aura/releases/download/$sampleTag/$sampleFilename"
    private val sampleChecksumsUrl = "https://github.com/anggasct/aura/releases/download/$sampleTag/SHA256SUMS.txt"
    private val sampleCdnUrl = "https://objects.githubusercontent.com/github-production-release-asset/aura/$sampleFilename"

    private fun manifestJson(
        schemaVersion: Int = 1,
        versionCode: Int = 42,
        versionName: String = "0.2.0",
        tag: String = sampleTag,
        apkFilename: String = sampleFilename,
        apkUrl: String = sampleApkUrl,
        sha256: String = sampleApkSha256,
        signingCertSha256: String = validCertSha256,
        pubDate: String = "2026-12-20T00:00:00Z",
        notes: String = "Signed release notes",
    ): String = """
        {
          "schema_version": $schemaVersion,
          "version_code": $versionCode,
          "version_name": "$versionName",
          "tag": "$tag",
          "apk_filename": "$apkFilename",
          "apk_url": "$apkUrl",
          "sha256": "$sha256",
          "signing_cert_sha256": "$signingCertSha256",
          "pub_date": "$pubDate",
          "notes": "$notes"
        }
    """.trimIndent()

    private fun tempUpdatesDir(): File = Files.createTempDirectory("aura-updates-test-").toFile()

    private fun inspector(
        installedCerts: Set<String> = setOf(validCertSha256),
        archivePackageName: String = "dev.aura.mobile",
        archiveVersionCode: Long = 42L,
        archiveCerts: Set<String> = setOf(validCertSha256),
        returnNullArchive: Boolean = false,
    ): ApkSigningInspector = object : ApkSigningInspector {
        override val expectedPackageName: String = "dev.aura.mobile"
        override fun installedSigningCertSha256s(): Set<String> = installedCerts
        override fun inspectArchive(apkFile: File): ApkArchiveMetadata? {
            if (returnNullArchive || !apkFile.isFile) return null
            return ApkArchiveMetadata(
                packageName = archivePackageName,
                versionCode = archiveVersionCode,
                signingCertSha256s = archiveCerts,
            )
        }
    }

    private fun responseOf(bytes: ByteArray, contentLength: Long? = bytes.size.toLong()): UpdateHttpResponse =
        UpdateHttpResponse(
            statusCode = 200,
            contentLength = contentLength,
            bodyStream = ByteArrayInputStream(bytes),
        )

    private fun redirectTo(location: String, code: Int = 302): UpdateHttpResponse =
        UpdateHttpResponse(statusCode = code, locationHeader = location)

    @Test
    fun directFossFlavorEnablesSelfUpdateAndManifestPermissions() {
        assertTrue(BuildConfig.ALLOW_SELF_UPDATE)
        val projectDir = File(System.getProperty("user.dir") ?: ".").canonicalFile
        val mergedManifest = File(
            projectDir,
            "build/intermediates/merged_manifests/directFossDebug/processDirectFossDebugManifest/AndroidManifest.xml",
        )
        assertTrue(mergedManifest.isFile, "Expected directFoss merged manifest at ${mergedManifest.path}")
        val xml = mergedManifest.readText()
        assertTrue(xml.contains("android.permission.REQUEST_INSTALL_PACKAGES"))
        assertTrue(xml.contains("DirectFossUpdateFileProvider"))
    }

    @Test
    fun rejectsNonHttpsAndUnpinnedUrls() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val badUrls = listOf(
                "http://github.com/anggasct/aura/releases/latest/download/mobile-release.json",
                "https://evil.example.com/anggasct/aura/releases/latest/download/mobile-release.json",
                "https://github.com.evil.com/anggasct/aura/releases/latest/download/mobile-release.json",
                "https://user:pass@github.com/anggasct/aura/releases/latest/download/mobile-release.json",
                "https://github.com:8443/anggasct/aura/releases/latest/download/mobile-release.json",
            )
            for (badUrl in badUrls) {
                var called = false
                val manager = DirectFossUpdateManager(
                    updatesRootDir = dir,
                    currentVersionCode = 10,
                    currentVersionName = "0.1.0",
                    isSupported = true,
                    manifestUrl = badUrl,
                    transport = UpdateHttpTransport {
                        called = true
                        responseOf(ByteArray(0))
                    },
                    signingInspector = inspector(),
                    installLauncher = ApkInstallLauncher {},
                    ioDispatcher = dispatcher,
                )
                val result = manager.checkForUpdate()
                val failure = assertIs<AppUpdateResult.Failure>(result)
                assertIs<UpdateError.InvalidUrl>(failure.error)
                assertFalse(called, "Transport must never be called for rejected URL: $badUrl")
            }
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun rejectsRedirectsToHttpOrUnpinnedHost() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val badTargets = listOf(
                "http://objects.githubusercontent.com/release/mobile-release.json",
                "https://evil.example.com/release/mobile-release.json",
                "https://release-assets.githubusercontent.com.attacker.net/mobile-release.json",
            )
            for (target in badTargets) {
                val requested = mutableListOf<String>()
                val manager = DirectFossUpdateManager(
                    updatesRootDir = dir,
                    currentVersionCode = 10,
                    currentVersionName = "0.1.0",
                    isSupported = true,
                    transport = UpdateHttpTransport { url ->
                        requested += url
                        redirectTo(target)
                    },
                    signingInspector = inspector(),
                    installLauncher = ApkInstallLauncher {},
                    ioDispatcher = dispatcher,
                )
                val result = manager.checkForUpdate()
                val failure = assertIs<AppUpdateResult.Failure>(result)
                assertIs<UpdateError.InvalidUrl>(failure.error)
                assertEquals(1, requested.size, "Must not follow rejected redirect target $target")
            }
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun rejectsDowngradeAndEqualVersionCodes() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val downgradeManager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 50,
                currentVersionName = "0.3.0",
                isSupported = true,
                transport = UpdateHttpTransport { responseOf(manifestJson(versionCode = 42).encodeToByteArray()) },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher {},
                ioDispatcher = dispatcher,
            )
            val downgradeCheck = assertIs<AppUpdateResult.Failure>(downgradeManager.checkForUpdate())
            assertIs<UpdateError.DowngradeRejected>(downgradeCheck.error)

            val equalManager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 42,
                currentVersionName = "0.2.0",
                isSupported = true,
                transport = UpdateHttpTransport { responseOf(manifestJson(versionCode = 42).encodeToByteArray()) },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher {},
                ioDispatcher = dispatcher,
            )
            assertEquals(AppUpdateResult.UpToDate, equalManager.checkForUpdate())

            val equalDownload = assertIs<AppUpdateResult.Failure>(
                equalManager.downloadAndVerify(
                    AppUpdateInfo(
                        versionCode = 42,
                        versionName = "0.2.0",
                        tag = sampleTag,
                        apkFilename = sampleFilename,
                        apkUrl = sampleApkUrl,
                        sha256 = sampleApkSha256,
                        signingCertSha256 = validCertSha256,
                        pubDate = "2026-12-20T00:00:00Z",
                        notes = "",
                    ),
                ),
            )
            assertIs<UpdateError.NotNewer>(equalDownload.error)
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun rejectsUnsafeApkFilenames() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val badNames = listOf("../escape.apk", "sub/aura.apk", "aura..evil.apk", "aura.zip", ".hidden.apk")
            for (badName in badNames) {
                val manager = DirectFossUpdateManager(
                    updatesRootDir = dir,
                    currentVersionCode = 10,
                    currentVersionName = "0.1.0",
                    isSupported = true,
                    transport = UpdateHttpTransport {
                        responseOf(
                            manifestJson(
                                apkFilename = badName,
                                apkUrl = "https://github.com/anggasct/aura/releases/download/$sampleTag/$badName",
                            ).encodeToByteArray(),
                        )
                    },
                    signingInspector = inspector(),
                    installLauncher = ApkInstallLauncher {},
                    ioDispatcher = dispatcher,
                )
                val failure = assertIs<AppUpdateResult.Failure>(manager.checkForUpdate())
                assertIs<UpdateError.InvalidFilename>(failure.error)
            }
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun abortsAndDeletesTempFileWhenSizeCapExceeded() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val oversizedBytes = ByteArray(4096) { 0x5A }
            val oversizedSha = DirectFossUpdateManager.sha256Hex(oversizedBytes)
            val manager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                transport = UpdateHttpTransport { url ->
                    when (url) {
                        DirectFossUpdateManager.DEFAULT_MANIFEST_URL ->
                            responseOf(manifestJson(sha256 = oversizedSha).encodeToByteArray())
                        sampleChecksumsUrl ->
                            responseOf("$oversizedSha  $sampleFilename\n".encodeToByteArray())
                        sampleApkUrl ->
                            responseOf(oversizedBytes, contentLength = null)
                        else -> UpdateHttpResponse(404)
                    }
                },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher {},
                ioDispatcher = dispatcher,
                maxApkBytes = 1024L,
            )
            val avail = assertIs<AppUpdateResult.Available>(manager.checkForUpdate())
            val result = assertIs<AppUpdateResult.Failure>(manager.downloadAndVerify(avail.info))
            assertIs<UpdateError.SizeExceeded>(result.error)
            assertTrue(dir.listFiles().orEmpty().isEmpty(), "Oversized temp file must be deleted")
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun rejectsSha256MismatchAgainstChecksumsAndDownloadedBytes() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val wrongSha = "f".repeat(64)
            val mismatchChecksumsManager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                transport = UpdateHttpTransport { url ->
                    when (url) {
                        DirectFossUpdateManager.DEFAULT_MANIFEST_URL ->
                            responseOf(manifestJson().encodeToByteArray())
                        sampleChecksumsUrl ->
                            responseOf("$wrongSha  $sampleFilename\n".encodeToByteArray())
                        sampleApkUrl ->
                            responseOf(sampleApkBytes)
                        else -> UpdateHttpResponse(404)
                    }
                },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher {},
                ioDispatcher = dispatcher,
            )
            val avail1 = assertIs<AppUpdateResult.Available>(mismatchChecksumsManager.checkForUpdate())
            val fail1 = assertIs<AppUpdateResult.Failure>(mismatchChecksumsManager.downloadAndVerify(avail1.info))
            assertIs<UpdateError.DigestMismatch>(fail1.error)

            val tamperedApkManager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                transport = UpdateHttpTransport { url ->
                    when (url) {
                        DirectFossUpdateManager.DEFAULT_MANIFEST_URL ->
                            responseOf(manifestJson().encodeToByteArray())
                        sampleChecksumsUrl ->
                            responseOf("$sampleApkSha256  $sampleFilename\n".encodeToByteArray())
                        sampleApkUrl ->
                            responseOf("tampered-apk-bytes".encodeToByteArray())
                        else -> UpdateHttpResponse(404)
                    }
                },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher {},
                ioDispatcher = dispatcher,
            )
            val avail2 = assertIs<AppUpdateResult.Available>(tamperedApkManager.checkForUpdate())
            val fail2 = assertIs<AppUpdateResult.Failure>(tamperedApkManager.downloadAndVerify(avail2.info))
            assertIs<UpdateError.DigestMismatch>(fail2.error)
            assertTrue(dir.listFiles().orEmpty().isEmpty(), "Tampered APK temp file must be deleted")
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun rejectsSigningCertificateMismatchAndDeletesTempFile() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            var installInvoked = false
            val manager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                transport = UpdateHttpTransport { url ->
                    when (url) {
                        DirectFossUpdateManager.DEFAULT_MANIFEST_URL ->
                            responseOf(manifestJson().encodeToByteArray())
                        sampleChecksumsUrl ->
                            responseOf("$sampleApkSha256  $sampleFilename\n".encodeToByteArray())
                        sampleApkUrl ->
                            responseOf(sampleApkBytes)
                        else -> UpdateHttpResponse(404)
                    }
                },
                signingInspector = inspector(
                    installedCerts = setOf(validCertSha256),
                    archiveCerts = setOf(wrongCertSha256),
                ),
                installLauncher = ApkInstallLauncher { installInvoked = true },
                ioDispatcher = dispatcher,
            )
            val avail = assertIs<AppUpdateResult.Available>(manager.checkForUpdate())
            val fail = assertIs<AppUpdateResult.Failure>(manager.downloadAndVerify(avail.info))
            assertIs<UpdateError.SignatureMismatch>(fail.error)
            assertFalse(installInvoked)
            assertTrue(dir.listFiles().orEmpty().isEmpty(), "Mismatched-cert APK temp file must be deleted")
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun succeedsWithPinnedRedirectDualDigestAndSigningCertContinuityAndExplicitInstall() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val installedFiles = mutableListOf<File>()
            val progressEvents = mutableListOf<AppUpdateProgress>()
            val manager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                transport = UpdateHttpTransport { url ->
                    when (url) {
                        DirectFossUpdateManager.DEFAULT_MANIFEST_URL ->
                            redirectTo("https://release-assets.githubusercontent.com/aura/mobile-release.json")
                        "https://release-assets.githubusercontent.com/aura/mobile-release.json" ->
                            responseOf(manifestJson().encodeToByteArray())
                        sampleChecksumsUrl ->
                            responseOf("$sampleApkSha256  $sampleFilename\n".encodeToByteArray())
                        sampleApkUrl ->
                            redirectTo(sampleCdnUrl)
                        sampleCdnUrl ->
                            responseOf(sampleApkBytes)
                        else -> UpdateHttpResponse(404)
                    }
                },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher { installedFiles += it },
                ioDispatcher = dispatcher,
            )

            val avail = assertIs<AppUpdateResult.Available>(manager.checkForUpdate())
            assertEquals(42, avail.info.versionCode)
            assertEquals("0.2.0", avail.info.versionName)

            val downloaded = assertIs<AppUpdateResult.Downloaded>(
                manager.downloadAndVerify(avail.info) { progressEvents += it },
            )
            assertTrue(progressEvents.isNotEmpty())
            assertEquals(sampleApkBytes.size.toLong(), progressEvents.last().bytesDownloaded)
            assertTrue(installedFiles.isEmpty(), "Install must never be triggered automatically after download")

            val installed = assertIs<AppUpdateResult.Installed>(
                manager.launchInstall(downloaded.info, downloaded.localPath),
            )
            assertEquals(avail.info, installed.info)
            assertEquals(1, installedFiles.size)
            assertEquals(File(downloaded.localPath).canonicalFile, installedFiles.single().canonicalFile)

            File(downloaded.localPath).writeBytes("corrupted-after-download".encodeToByteArray())
            val tamperedInstall = assertIs<AppUpdateResult.Failure>(
                manager.launchInstall(downloaded.info, downloaded.localPath),
            )
            assertIs<UpdateError.DigestMismatch>(tamperedInstall.error)
            assertFalse(File(downloaded.localPath).exists(), "Tampered cached APK must be deleted")
            assertEquals(1, installedFiles.size)
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun propagatesCancellationExceptionWithoutSwallowing() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            val manager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                transport = UpdateHttpTransport { throw CancellationException("cancelled") },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher {},
                ioDispatcher = dispatcher,
            )
            assertFailsWith<CancellationException> {
                manager.checkForUpdate()
            }
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun controllerExposesAppUpdateLifecycleOnlyWhenSupported() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            var launched = false
            val manager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                transport = UpdateHttpTransport { url ->
                    when (url) {
                        DirectFossUpdateManager.DEFAULT_MANIFEST_URL ->
                            responseOf(manifestJson().encodeToByteArray())
                        sampleChecksumsUrl ->
                            responseOf("$sampleApkSha256  $sampleFilename\n".encodeToByteArray())
                        sampleApkUrl ->
                            responseOf(sampleApkBytes)
                        else -> UpdateHttpResponse(404)
                    }
                },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher { launched = true },
                ioDispatcher = dispatcher,
            )

            val mockEngine = MockEngine { respond("{}", HttpStatusCode.OK) }
            val api = AuraApiClient(engine = mockEngine)
            val realtime = AuraRealtimeClient(api.httpClient)
            val credStore = StubCredentialStore()
            val localStore = StubLocalStore()
            val hwKeys = StubHardwareKeyStore()

            val controller = AuraAppController(
                scope = backgroundScope,
                api = api,
                realtime = realtime,
                localStore = localStore,
                credentialStore = credStore,
                pairingCoordinator = PairingCoordinator(api, hwKeys, credStore),
                outboxCoordinator = OutboxCoordinator(api, localStore, credStore) { 0L },
                approvalCoordinator = ApprovalCoordinator(api, hwKeys, credStore, localStore),
                revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, hwKeys),
                appUpdateManager = manager,
            )

            assertTrue(controller.state.value.appUpdate.supported)
            assertEquals(AppUpdatePhase.IDLE, controller.state.value.appUpdate.phase)

            controller.checkForAppUpdate()
            runCurrent()
            assertEquals(AppUpdatePhase.AVAILABLE, controller.state.value.appUpdate.phase)
            assertEquals("0.2.0", controller.state.value.appUpdate.availableUpdate?.versionName)

            controller.downloadAndVerifyAppUpdate()
            runCurrent()
            assertEquals(AppUpdatePhase.READY_TO_INSTALL, controller.state.value.appUpdate.phase)
            assertFalse(launched)

            controller.installVerifiedAppUpdate()
            runCurrent()
            assertTrue(launched)
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun allowsGithubReleasesHostAndDefaultsManifestByBuildType() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val dir = tempUpdatesDir()
        try {
            assertTrue("github-releases.githubusercontent.com" in DirectFossUpdateManager.ALLOWED_HOSTS)
            assertEquals(
                DirectFossUpdateManager.PREVIEW_MANIFEST_URL,
                DirectFossUpdateManager.defaultManifestUrlForBuild(isDebug = true),
            )
            assertEquals(
                DirectFossUpdateManager.RELEASE_MANIFEST_URL,
                DirectFossUpdateManager.defaultManifestUrlForBuild(isDebug = false),
            )
            assertEquals(
                if (BuildConfig.DEBUG) DirectFossUpdateManager.PREVIEW_MANIFEST_URL else DirectFossUpdateManager.RELEASE_MANIFEST_URL,
                DirectFossUpdateManager.defaultManifestUrlForBuild(),
            )

            val ghReleasesManifest = "https://github-releases.githubusercontent.com/12345/mobile-release.json"
            val ghReleasesApk = "https://github-releases.githubusercontent.com/12345/$sampleFilename"
            val manager = DirectFossUpdateManager(
                updatesRootDir = dir,
                currentVersionCode = 10,
                currentVersionName = "0.1.0",
                isSupported = true,
                manifestUrl = DirectFossUpdateManager.PREVIEW_MANIFEST_URL,
                transport = UpdateHttpTransport { url ->
                    when (url) {
                        DirectFossUpdateManager.PREVIEW_MANIFEST_URL -> redirectTo(ghReleasesManifest)
                        ghReleasesManifest -> responseOf(manifestJson().encodeToByteArray())
                        sampleChecksumsUrl -> responseOf("$sampleApkSha256  $sampleFilename\n".encodeToByteArray())
                        sampleApkUrl -> redirectTo(ghReleasesApk)
                        ghReleasesApk -> responseOf(sampleApkBytes)
                        else -> UpdateHttpResponse(404)
                    }
                },
                signingInspector = inspector(),
                installLauncher = ApkInstallLauncher {},
                ioDispatcher = dispatcher,
            )

            val avail = assertIs<AppUpdateResult.Available>(manager.checkForUpdate())
            assertEquals(42, avail.info.versionCode)
            val downloaded = assertIs<AppUpdateResult.Downloaded>(manager.downloadAndVerify(avail.info))
            assertTrue(File(downloaded.localPath).isFile)
        } finally {
            dir.deleteRecursively()
        }
    }

    private class StubCredentialStore : SecureCredentialStore {
        private var current: PairedDeviceState? = null
        override suspend fun load(): PairedDeviceState? = current
        override suspend fun save(state: PairedDeviceState) {
            current = state
        }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            current = current?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {
            val st = current ?: return
            current = st.copy(
                appLockEnabled = appLockEnabled ?: st.appLockEnabled,
                palette = palette ?: st.palette,
                themeMode = themeMode ?: st.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: st.quietHoursEnabled,
            )
        }
        override suspend fun wipeAll() {
            current = null
        }
    }

    private class StubHardwareKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ecdsa_p256", "BA==")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("asn1_der", "MEQCIA==")
        override suspend fun deleteUnlockKey() = Unit
    }

    private class StubLocalStore : AuraLocalStore {
        override suspend fun upsertSessions(sessions: List<SessionSummary>) = Unit
        override suspend fun listSessions(): List<SessionSummary> = emptyList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) = Unit
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = emptyList()
        override suspend fun latestEventSequence(sessionId: String): Long = 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) = Unit
        override suspend fun upsertApproval(approval: ApprovalCardView) = Unit
        override suspend fun listApprovals(): List<ApprovalCardView> = emptyList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = Unit
        override suspend fun upsertClarification(clarification: ClarificationView) = Unit
        override suspend fun listClarifications(): List<ClarificationView> = emptyList()
        override suspend fun enqueueOutbox(message: OutboxMessage) = Unit
        override suspend fun listPendingOutbox(): List<OutboxMessage> = emptyList()
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = emptyList()
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) = Unit
        override suspend fun deleteOutbox(idempotencyKey: String) = Unit
        override suspend fun wipeAll() = Unit
    }
}
