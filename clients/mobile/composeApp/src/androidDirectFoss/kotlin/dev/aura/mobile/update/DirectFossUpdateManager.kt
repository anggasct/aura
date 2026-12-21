package dev.aura.mobile.update

import android.content.Context
import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.content.pm.Signature
import android.os.Build
import androidx.core.content.FileProvider
import dev.aura.mobile.BuildConfig
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.InputStream
import java.net.URI
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.security.MessageDigest
import java.util.concurrent.TimeUnit
import kotlin.coroutines.coroutineContext

internal data class UpdateHttpResponse(
    val statusCode: Int,
    val locationHeader: String? = null,
    val contentLength: Long? = null,
    val bodyStream: InputStream = InputStream.nullInputStream(),
    private val onClose: () -> Unit = {},
) : AutoCloseable {
    override fun close() {
        runCatching { bodyStream.close() }
        runCatching { onClose() }
    }
}

internal fun interface UpdateHttpTransport {
    suspend fun get(url: String): UpdateHttpResponse
}

internal data class ApkArchiveMetadata(
    val packageName: String,
    val versionCode: Long,
    val signingCertSha256s: Set<String>,
)

internal interface ApkSigningInspector {
    val expectedPackageName: String
    fun installedSigningCertSha256s(): Set<String>
    fun inspectArchive(apkFile: File): ApkArchiveMetadata?
}

internal fun interface ApkInstallLauncher {
    fun launchApkInstall(apkFile: File)
}

@Serializable
private data class MobileReleaseManifestPayload(
    @SerialName("schema_version")
    val schemaVersion: Int,
    @SerialName("version_code")
    val versionCode: Int,
    @SerialName("version_name")
    val versionName: String,
    val tag: String,
    @SerialName("apk_filename")
    val apkFilename: String,
    @SerialName("apk_url")
    val apkUrl: String,
    val sha256: String,
    @SerialName("signing_cert_sha256")
    val signingCertSha256: String,
    @SerialName("pub_date")
    val pubDate: String = "",
    val notes: String = "",
)

private class OkHttpUpdateHttpTransport(
    private val client: OkHttpClient = OkHttpClient.Builder()
        .followRedirects(false)
        .followSslRedirects(false)
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(60, TimeUnit.SECONDS)
        .callTimeout(5, TimeUnit.MINUTES)
        .build(),
) : UpdateHttpTransport {
    override suspend fun get(url: String): UpdateHttpResponse {
        val request = Request.Builder()
            .url(url)
            .header("Accept", "application/json, text/plain, application/octet-stream")
            .get()
            .build()
        val call = client.newCall(request)
        val handle = coroutineContext[Job]?.invokeOnCompletion { cause ->
            if (cause != null) {
                call.cancel()
            }
        }
        try {
            val response = call.execute()
            val body = response.body
            val contentLength = body?.contentLength()?.takeIf { it >= 0L }
            return UpdateHttpResponse(
                statusCode = response.code,
                locationHeader = response.header("Location"),
                contentLength = contentLength,
                bodyStream = body?.byteStream() ?: InputStream.nullInputStream(),
                onClose = { response.close() },
            )
        } finally {
            handle?.dispose()
        }
    }
}

private class AndroidApkSigningInspector(
    private val context: Context,
) : ApkSigningInspector {
    override val expectedPackageName: String
        get() = context.packageName

    override fun installedSigningCertSha256s(): Set<String> {
        val pm = context.packageManager
        val info = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.getPackageInfo(
                context.packageName,
                PackageManager.PackageInfoFlags.of(PackageManager.GET_SIGNING_CERTIFICATES.toLong()),
            )
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            @Suppress("DEPRECATION")
            pm.getPackageInfo(context.packageName, PackageManager.GET_SIGNING_CERTIFICATES)
        } else {
            @Suppress("DEPRECATION")
            pm.getPackageInfo(context.packageName, PackageManager.GET_SIGNATURES)
        }
        return extractSigningCertSha256s(info)
    }

    override fun inspectArchive(apkFile: File): ApkArchiveMetadata? {
        val pm = context.packageManager
        val info = (if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.getPackageArchiveInfo(
                apkFile.absolutePath,
                PackageManager.PackageInfoFlags.of(PackageManager.GET_SIGNING_CERTIFICATES.toLong()),
            )
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            @Suppress("DEPRECATION")
            pm.getPackageArchiveInfo(apkFile.absolutePath, PackageManager.GET_SIGNING_CERTIFICATES)
        } else {
            @Suppress("DEPRECATION")
            pm.getPackageArchiveInfo(apkFile.absolutePath, PackageManager.GET_SIGNATURES)
        }) ?: return null

        val pkgName = info.packageName?.takeIf { it.isNotBlank() } ?: return null
        val versionCode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            info.longVersionCode
        } else {
            @Suppress("DEPRECATION")
            info.versionCode.toLong()
        }
        val certs = extractSigningCertSha256s(info)
        return ApkArchiveMetadata(
            packageName = pkgName,
            versionCode = versionCode,
            signingCertSha256s = certs,
        )
    }

    private fun extractSigningCertSha256s(info: PackageInfo): Set<String> {
        val signatures: Array<Signature> = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            val signingInfo = info.signingInfo ?: return emptySet()
            signingInfo.apkContentsSigners ?: return emptySet()
        } else {
            @Suppress("DEPRECATION")
            info.signatures ?: return emptySet()
        }
        if (signatures.isEmpty()) return emptySet()
        return signatures.mapTo(linkedSetOf()) { sig ->
            DirectFossUpdateManager.sha256Hex(sig.toByteArray())
        }
    }
}

private class AndroidApkInstallLauncher(
    private val context: Context,
) : ApkInstallLauncher {
    override fun launchApkInstall(apkFile: File) {
        val authority = "${context.packageName}.updateprovider"
        val uri = FileProvider.getUriForFile(context, authority, apkFile)
        val intent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, DirectFossUpdateManager.APK_MIME_TYPE)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        context.startActivity(intent)
    }
}

class DirectFossUpdateManager internal constructor(
    private val updatesRootDir: File,
    override val currentVersionCode: Int,
    override val currentVersionName: String,
    override val isSupported: Boolean = BuildConfig.ALLOW_SELF_UPDATE,
    private val manifestUrl: String = DEFAULT_MANIFEST_URL,
    private val transport: UpdateHttpTransport = OkHttpUpdateHttpTransport(),
    private val signingInspector: ApkSigningInspector,
    private val installLauncher: ApkInstallLauncher,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
    private val maxApkBytes: Long = MAX_APK_BYTES,
) : AppUpdateManager {

    companion object {
        const val RELEASE_MANIFEST_URL: String =
            "https://github.com/anggasct/aura/releases/latest/download/mobile-release.json"
        const val DEFAULT_MANIFEST_URL: String = RELEASE_MANIFEST_URL
        const val PREVIEW_MANIFEST_URL: String =
            "https://github.com/anggasct/aura/releases/download/mobile-latest/mobile-release.json"
        const val MAX_APK_BYTES: Long = 150L * 1024L * 1024L
        const val MAX_TEXT_RESPONSE_BYTES: Long = 64L * 1024L
        const val MAX_REDIRECTS: Int = 5
        const val APK_MIME_TYPE: String = "application/vnd.android.package-archive"

        val ALLOWED_HOSTS: Set<String> = setOf(
            "github.com",
            "objects.githubusercontent.com",
            "release-assets.githubusercontent.com",
            "github-releases.githubusercontent.com",
        )

        fun defaultManifestUrlForBuild(isDebug: Boolean = BuildConfig.DEBUG): String =
            if (isDebug) PREVIEW_MANIFEST_URL else RELEASE_MANIFEST_URL

        private val SAFE_APK_FILENAME_REGEX = Regex("^[A-Za-z0-9][A-Za-z0-9._-]{0,120}\\.apk$")
        private val HEX_SHA256_REGEX = Regex("^[0-9a-f]{64}$")
        private val CHECKSUM_LINE_REGEX = Regex("^([0-9a-fA-F]{64})\\s+\\*?(\\S+)$")
        private val manifestJson = Json {
            ignoreUnknownKeys = true
            isLenient = false
        }

        fun create(
            context: Context,
            manifestUrl: String = defaultManifestUrlForBuild(),
            ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
        ): DirectFossUpdateManager {
            val appContext = context.applicationContext
            return DirectFossUpdateManager(
                updatesRootDir = File(appContext.cacheDir, "updates"),
                currentVersionCode = BuildConfig.VERSION_CODE,
                currentVersionName = BuildConfig.VERSION_NAME,
                isSupported = BuildConfig.ALLOW_SELF_UPDATE,
                manifestUrl = manifestUrl,
                transport = OkHttpUpdateHttpTransport(),
                signingInspector = AndroidApkSigningInspector(appContext),
                installLauncher = AndroidApkInstallLauncher(appContext),
                ioDispatcher = ioDispatcher,
            )
        }

        internal fun validatePinnedHttpsUrl(rawUrl: String): URI? {
            val trimmed = rawUrl.trim()
            if (trimmed.isEmpty() || trimmed.any { it.isISOControl() || it.isWhitespace() }) {
                return null
            }
            val uri = try {
                URI(trimmed)
            } catch (_: Exception) {
                return null
            }
            if (!uri.scheme.equals("https", ignoreCase = true)) {
                return null
            }
            if (!uri.rawUserInfo.isNullOrEmpty()) {
                return null
            }
            if (uri.port != -1 && uri.port != 443) {
                return null
            }
            val normalizedHost = uri.host?.lowercase()?.trimEnd('.') ?: return null
            if (normalizedHost !in ALLOWED_HOSTS) {
                return null
            }
            return uri
        }

        internal fun isSafeApkFilename(filename: String): Boolean {
            if (filename.contains("..") || filename.contains('/') || filename.contains('\\')) {
                return false
            }
            return SAFE_APK_FILENAME_REGEX.matches(filename)
        }

        internal fun parseChecksumsFile(content: String, expectedFilename: String): String? {
            var matchedDigest: String? = null
            for (rawLine in content.lineSequence()) {
                val line = rawLine.trim()
                if (line.isEmpty()) continue
                val match = CHECKSUM_LINE_REGEX.matchEntire(line) ?: continue
                val digest = match.groupValues[1].lowercase()
                val filename = match.groupValues[2]
                if (filename == expectedFilename) {
                    if (matchedDigest != null && !constantTimeEqualsHex(matchedDigest, digest)) {
                        return null
                    }
                    matchedDigest = digest
                }
            }
            return matchedDigest
        }

        internal fun deriveChecksumsUrl(apkUrl: String): String? {
            val uri = validatePinnedHttpsUrl(apkUrl) ?: return null
            val path = uri.rawPath ?: return null
            val lastSlash = path.lastIndexOf('/')
            if (lastSlash < 0) return null
            val parentPath = path.substring(0, lastSlash + 1)
            val resolved = uri.resolve("${parentPath}SHA256SUMS.txt")
            return validatePinnedHttpsUrl(resolved.toString())?.toString()
        }

        internal fun constantTimeEqualsHex(a: String, b: String): Boolean {
            val bytesA = hexToBytesOrNull(a) ?: return false
            val bytesB = hexToBytesOrNull(b) ?: return false
            return MessageDigest.isEqual(bytesA, bytesB)
        }

        internal fun hexToBytesOrNull(hex: String): ByteArray? {
            val lower = hex.lowercase()
            if (!HEX_SHA256_REGEX.matches(lower)) return null
            val out = ByteArray(32)
            for (i in 0 until 32) {
                val hi = Character.digit(lower[i * 2], 16)
                val lo = Character.digit(lower[i * 2 + 1], 16)
                if (hi < 0 || lo < 0) return null
                out[i] = ((hi shl 4) or lo).toByte()
            }
            return out
        }

        internal fun sha256Hex(bytes: ByteArray): String {
            val digest = MessageDigest.getInstance("SHA-256").digest(bytes)
            return bytesToHex(digest)
        }

        internal fun bytesToHex(bytes: ByteArray): String {
            val chars = CharArray(bytes.size * 2)
            val alphabet = "0123456789abcdef"
            for (i in bytes.indices) {
                val v = bytes[i].toInt() and 0xFF
                chars[i * 2] = alphabet[v ushr 4]
                chars[i * 2 + 1] = alphabet[v and 0x0F]
            }
            return String(chars)
        }
    }

    override suspend fun checkForUpdate(): AppUpdateResult {
        if (!isSupported) {
            return AppUpdateResult.Failure(UpdateError.Unsupported)
        }
        return withContext(ioDispatcher) {
            try {
                val manifestBytes = fetchBoundedBytes(manifestUrl, MAX_TEXT_RESPONSE_BYTES)
                    .getOrElse { return@withContext AppUpdateResult.Failure(it) }
                val payload = try {
                    manifestJson.decodeFromString(
                        MobileReleaseManifestPayload.serializer(),
                        manifestBytes.toString(Charsets.UTF_8),
                    )
                } catch (_: Exception) {
                    return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidManifest("Malformed release manifest JSON."),
                    )
                }
                val info = validateManifest(payload)
                    .getOrElse { return@withContext AppUpdateResult.Failure(it) }

                when {
                    info.versionCode < currentVersionCode ->
                        AppUpdateResult.Failure(
                            UpdateError.DowngradeRejected(
                                currentVersionCode = currentVersionCode,
                                remoteVersionCode = info.versionCode,
                            ),
                        )
                    info.versionCode == currentVersionCode ->
                        AppUpdateResult.UpToDate
                    else ->
                        AppUpdateResult.Available(info)
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                AppUpdateResult.Failure(
                    UpdateError.NetworkError(t.message?.take(200) ?: "Failed to check for updates."),
                )
            }
        }
    }

    override suspend fun downloadAndVerify(
        info: AppUpdateInfo,
        onProgress: (AppUpdateProgress) -> Unit,
    ): AppUpdateResult {
        if (!isSupported) {
            return AppUpdateResult.Failure(UpdateError.Unsupported)
        }
        return withContext(ioDispatcher) {
            try {
                when {
                    info.versionCode < currentVersionCode ->
                        return@withContext AppUpdateResult.Failure(
                            UpdateError.DowngradeRejected(currentVersionCode, info.versionCode),
                        )
                    info.versionCode == currentVersionCode ->
                        return@withContext AppUpdateResult.Failure(
                            UpdateError.NotNewer(currentVersionCode, info.versionCode),
                        )
                }

                if (!isSafeApkFilename(info.apkFilename)) {
                    return@withContext AppUpdateResult.Failure(UpdateError.InvalidFilename(info.apkFilename))
                }
                val validatedApkUri = validatePinnedHttpsUrl(info.apkUrl)
                    ?: return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidUrl("APK download URL is not a pinned HTTPS GitHub Releases URL."),
                    )
                val urlBasename = validatedApkUri.rawPath?.substringAfterLast('/').orEmpty()
                if (urlBasename != info.apkFilename) {
                    return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidManifest("APK filename does not match download URL path."),
                    )
                }
                val manifestShaBytes = hexToBytesOrNull(info.sha256)
                    ?: return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidManifest("Manifest SHA-256 digest is invalid."),
                    )
                val manifestCertBytes = hexToBytesOrNull(info.signingCertSha256)
                    ?: return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidManifest("Manifest signing certificate digest is invalid."),
                    )

                val checksumsUrl = deriveChecksumsUrl(info.apkUrl)
                    ?: return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidUrl("Unable to derive pinned SHA256SUMS.txt URL."),
                    )
                val checksumsBytes = fetchBoundedBytes(checksumsUrl, MAX_TEXT_RESPONSE_BYTES)
                    .getOrElse { return@withContext AppUpdateResult.Failure(it) }
                val checksumsDigestHex = parseChecksumsFile(
                    checksumsBytes.toString(Charsets.UTF_8),
                    info.apkFilename,
                ) ?: return@withContext AppUpdateResult.Failure(
                    UpdateError.DigestMismatch("Matching entry not found in SHA256SUMS.txt."),
                )
                val checksumsShaBytes = hexToBytesOrNull(checksumsDigestHex)
                    ?: return@withContext AppUpdateResult.Failure(
                        UpdateError.DigestMismatch("Invalid digest entry in SHA256SUMS.txt."),
                    )
                if (!MessageDigest.isEqual(manifestShaBytes, checksumsShaBytes)) {
                    return@withContext AppUpdateResult.Failure(
                        UpdateError.DigestMismatch("Manifest SHA-256 does not match SHA256SUMS.txt."),
                    )
                }

                if (!updatesRootDir.exists() && !updatesRootDir.mkdirs()) {
                    return@withContext AppUpdateResult.Failure(
                        UpdateError.InstallError("Unable to create private updates cache directory."),
                    )
                }
                val canonicalRoot = updatesRootDir.canonicalFile
                val stagedFile = File(canonicalRoot, "unverified-${info.apkFilename}")
                val finalFile = File(canonicalRoot, info.apkFilename)
                if (stagedFile.canonicalFile.parentFile != canonicalRoot ||
                    finalFile.canonicalFile.parentFile != canonicalRoot
                ) {
                    return@withContext AppUpdateResult.Failure(UpdateError.InvalidFilename(info.apkFilename))
                }
                if (stagedFile.exists()) {
                    stagedFile.delete()
                }

                var promoted = false
                try {
                    val computedDigest = downloadStreamToFile(
                        url = info.apkUrl,
                        destination = stagedFile,
                        onProgress = onProgress,
                    ).getOrElse { return@withContext AppUpdateResult.Failure(it) }

                    if (!MessageDigest.isEqual(computedDigest, manifestShaBytes) ||
                        !MessageDigest.isEqual(computedDigest, checksumsShaBytes)
                    ) {
                        return@withContext AppUpdateResult.Failure(
                            UpdateError.DigestMismatch("Downloaded APK SHA-256 digest mismatch."),
                        )
                    }

                    val certCheckError = verifySigningContinuity(
                        apkFile = stagedFile,
                        expectedVersionCode = info.versionCode,
                        expectedManifestCertBytes = manifestCertBytes,
                    )
                    if (certCheckError != null) {
                        return@withContext AppUpdateResult.Failure(certCheckError)
                    }

                    Files.move(
                        stagedFile.toPath(),
                        finalFile.toPath(),
                        StandardCopyOption.REPLACE_EXISTING,
                    )
                    promoted = true
                    AppUpdateResult.Downloaded(info = info, localPath = finalFile.absolutePath)
                } finally {
                    if (!promoted && stagedFile.exists()) {
                        stagedFile.delete()
                    }
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                AppUpdateResult.Failure(
                    UpdateError.NetworkError(t.message?.take(200) ?: "Failed to download update."),
                )
            }
        }
    }

    override suspend fun launchInstall(
        info: AppUpdateInfo,
        verifiedLocalPath: String,
    ): AppUpdateResult {
        if (!isSupported) {
            return AppUpdateResult.Failure(UpdateError.Unsupported)
        }
        return withContext(ioDispatcher) {
            try {
                if (info.versionCode <= currentVersionCode) {
                    val err = if (info.versionCode < currentVersionCode) {
                        UpdateError.DowngradeRejected(currentVersionCode, info.versionCode)
                    } else {
                        UpdateError.NotNewer(currentVersionCode, info.versionCode)
                    }
                    return@withContext AppUpdateResult.Failure(err)
                }
                if (!isSafeApkFilename(info.apkFilename)) {
                    return@withContext AppUpdateResult.Failure(UpdateError.InvalidFilename(info.apkFilename))
                }
                val manifestShaBytes = hexToBytesOrNull(info.sha256)
                    ?: return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidManifest("Manifest SHA-256 digest is invalid."),
                    )
                val manifestCertBytes = hexToBytesOrNull(info.signingCertSha256)
                    ?: return@withContext AppUpdateResult.Failure(
                        UpdateError.InvalidManifest("Manifest signing certificate digest is invalid."),
                    )

                val canonicalRoot = updatesRootDir.canonicalFile
                val expectedFile = File(canonicalRoot, info.apkFilename).canonicalFile
                val providedFile = File(verifiedLocalPath).canonicalFile
                if (providedFile != expectedFile || providedFile.parentFile != canonicalRoot || !providedFile.isFile) {
                    return@withContext AppUpdateResult.Failure(
                        UpdateError.InstallError("Verified update package is missing or invalid."),
                    )
                }

                val fileLength = providedFile.length()
                if (fileLength <= 0L || fileLength > maxApkBytes) {
                    providedFile.delete()
                    return@withContext AppUpdateResult.Failure(UpdateError.SizeExceeded(maxApkBytes))
                }

                val computedDigest = computeFileSha256Bounded(providedFile, maxApkBytes)
                    ?: run {
                        providedFile.delete()
                        return@withContext AppUpdateResult.Failure(UpdateError.SizeExceeded(maxApkBytes))
                    }
                if (!MessageDigest.isEqual(computedDigest, manifestShaBytes)) {
                    providedFile.delete()
                    return@withContext AppUpdateResult.Failure(
                        UpdateError.DigestMismatch("Cached APK digest verification failed before install."),
                    )
                }

                val certError = verifySigningContinuity(
                    apkFile = providedFile,
                    expectedVersionCode = info.versionCode,
                    expectedManifestCertBytes = manifestCertBytes,
                )
                if (certError != null) {
                    providedFile.delete()
                    return@withContext AppUpdateResult.Failure(certError)
                }

                installLauncher.launchApkInstall(providedFile)
                AppUpdateResult.Installed(info)
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                AppUpdateResult.Failure(
                    UpdateError.InstallError(t.message?.take(200) ?: "Unable to launch package installer."),
                )
            }
        }
    }

    private fun validateManifest(payload: MobileReleaseManifestPayload): Outcome<AppUpdateInfo> {
        if (payload.schemaVersion != 1) {
            return Outcome.Err(
                UpdateError.InvalidManifest("Unsupported release manifest schema version ${payload.schemaVersion}."),
            )
        }
        if (payload.versionCode <= 0) {
            return Outcome.Err(UpdateError.InvalidManifest("Manifest version_code must be positive."))
        }
        val versionName = payload.versionName.trim()
        val tag = payload.tag.trim()
        val apkFilename = payload.apkFilename.trim()
        val apkUrl = payload.apkUrl.trim()
        val sha256 = payload.sha256.trim().lowercase()
        val signingCertSha256 = payload.signingCertSha256.trim().lowercase()

        if (versionName.isEmpty() || tag.isEmpty()) {
            return Outcome.Err(UpdateError.InvalidManifest("Manifest version_name and tag are required."))
        }
        if (!isSafeApkFilename(apkFilename)) {
            return Outcome.Err(UpdateError.InvalidFilename(apkFilename))
        }
        val parsedUri = validatePinnedHttpsUrl(apkUrl)
            ?: return Outcome.Err(
                UpdateError.InvalidUrl("Manifest apk_url must use HTTPS on a pinned GitHub Releases host."),
            )
        val urlBasename = parsedUri.rawPath?.substringAfterLast('/').orEmpty()
        if (urlBasename != apkFilename) {
            return Outcome.Err(UpdateError.InvalidManifest("Manifest apk_filename does not match apk_url."))
        }
        if (!HEX_SHA256_REGEX.matches(sha256) || !HEX_SHA256_REGEX.matches(signingCertSha256)) {
            return Outcome.Err(UpdateError.InvalidManifest("Manifest SHA-256 fields must be 64 lowercase hex characters."))
        }

        return Outcome.Ok(
            AppUpdateInfo(
                versionCode = payload.versionCode,
                versionName = versionName,
                tag = tag,
                apkFilename = apkFilename,
                apkUrl = apkUrl,
                sha256 = sha256,
                signingCertSha256 = signingCertSha256,
                pubDate = payload.pubDate.trim(),
                notes = payload.notes.trim(),
            ),
        )
    }

    private fun verifySigningContinuity(
        apkFile: File,
        expectedVersionCode: Int,
        expectedManifestCertBytes: ByteArray,
    ): UpdateError? {
        val installedCerts = signingInspector.installedSigningCertSha256s()
            .mapNotNull { hexToBytesOrNull(it) }
        if (installedCerts.isEmpty()) {
            return UpdateError.SignatureMismatch("Unable to read currently installed signing certificate.")
        }

        val archiveMeta = signingInspector.inspectArchive(apkFile)
            ?: return UpdateError.SignatureMismatch("Unable to inspect downloaded APK signing certificates.")
        if (archiveMeta.packageName != signingInspector.expectedPackageName) {
            return UpdateError.SignatureMismatch("Downloaded APK package name does not match installed application.")
        }
        if (archiveMeta.versionCode <= currentVersionCode.toLong() ||
            archiveMeta.versionCode != expectedVersionCode.toLong()
        ) {
            return UpdateError.SignatureMismatch("Downloaded APK version code does not match verified release metadata.")
        }
        val archiveCerts = archiveMeta.signingCertSha256s.mapNotNull { hexToBytesOrNull(it) }
        if (archiveCerts.isEmpty() || archiveCerts.size != archiveMeta.signingCertSha256s.size) {
            return UpdateError.SignatureMismatch("Downloaded APK contains no valid signing certificates.")
        }

        val allArchiveCertsInstalled = archiveCerts.all { archiveCert ->
            installedCerts.any { installedCert -> MessageDigest.isEqual(archiveCert, installedCert) }
        }
        val allInstalledCertsPresent = installedCerts.all { installedCert ->
            archiveCerts.any { archiveCert -> MessageDigest.isEqual(archiveCert, installedCert) }
        }
        if (!allArchiveCertsInstalled || !allInstalledCertsPresent) {
            return UpdateError.SignatureMismatch("Downloaded APK signing certificate does not match installed app.")
        }

        val manifestCertMatchesArchive = archiveCerts.any { archiveCert ->
            MessageDigest.isEqual(archiveCert, expectedManifestCertBytes)
        }
        if (!manifestCertMatchesArchive) {
            return UpdateError.SignatureMismatch("Downloaded APK signing certificate does not match release manifest.")
        }

        return null
    }

    private suspend fun fetchBoundedBytes(url: String, maxBytes: Long): Outcome<ByteArray> {
        return executePinnedGet(url, maxBytes) { _, stream ->
            val out = ByteArrayOutputStream()
            val buffer = ByteArray(8 * 1024)
            var total = 0L
            while (true) {
                coroutineContext.ensureActive()
                val read = stream.read(buffer)
                if (read < 0) break
                if (read == 0) continue
                total += read
                if (total > maxBytes) {
                    return@executePinnedGet Outcome.Err(UpdateError.SizeExceeded(maxBytes))
                }
                out.write(buffer, 0, read)
            }
            Outcome.Ok(out.toByteArray())
        }
    }

    private suspend fun downloadStreamToFile(
        url: String,
        destination: File,
        onProgress: (AppUpdateProgress) -> Unit,
    ): Outcome<ByteArray> {
        return executePinnedGet(url, maxApkBytes) { contentLength, stream ->
            val digest = MessageDigest.getInstance("SHA-256")
            val buffer = ByteArray(16 * 1024)
            var total = 0L
            FileOutputStream(destination).use { out ->
                while (true) {
                    coroutineContext.ensureActive()
                    val read = stream.read(buffer)
                    if (read < 0) break
                    if (read == 0) continue
                    total += read
                    if (total > maxApkBytes) {
                        return@executePinnedGet Outcome.Err(UpdateError.SizeExceeded(maxApkBytes))
                    }
                    digest.update(buffer, 0, read)
                    out.write(buffer, 0, read)
                    onProgress(AppUpdateProgress(bytesDownloaded = total, totalBytes = contentLength))
                }
                out.flush()
                out.fd.sync()
            }
            Outcome.Ok(digest.digest())
        }
    }

    private suspend fun <T> executePinnedGet(
        initialUrl: String,
        maxBytes: Long,
        consume: suspend (contentLength: Long?, stream: InputStream) -> Outcome<T>,
    ): Outcome<T> {
        var currentUri = validatePinnedHttpsUrl(initialUrl)
            ?: return Outcome.Err(
                UpdateError.InvalidUrl("Update URL must use HTTPS on a pinned GitHub Releases host."),
            )

        for (hop in 0..MAX_REDIRECTS) {
            coroutineContext.ensureActive()
            val response = try {
                transport.get(currentUri.toString())
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                return Outcome.Err(UpdateError.NetworkError(t.message?.take(200) ?: "Network error."))
            }

            response.use { resp ->
                if (resp.statusCode in setOf(301, 302, 303, 307, 308)) {
                    if (hop == MAX_REDIRECTS) {
                        return Outcome.Err(UpdateError.InvalidUrl("Exceeded maximum redirect hops."))
                    }
                    val location = resp.locationHeader?.trim().orEmpty()
                    if (location.isEmpty()) {
                        return Outcome.Err(UpdateError.InvalidUrl("Redirect response missing Location header."))
                    }
                    val resolved = try {
                        currentUri.resolve(location)
                    } catch (_: Exception) {
                        return Outcome.Err(UpdateError.InvalidUrl("Malformed redirect Location URL."))
                    }
                    currentUri = validatePinnedHttpsUrl(resolved.toString())
                        ?: return Outcome.Err(
                            UpdateError.InvalidUrl("Rejected redirect to non-HTTPS or unpinned host."),
                        )
                    return@use
                }

                if (resp.statusCode != 200) {
                    return Outcome.Err(
                        UpdateError.NetworkError("Update endpoint returned HTTP ${resp.statusCode}."),
                    )
                }
                val declaredLength = resp.contentLength
                if (declaredLength != null && declaredLength > maxBytes) {
                    return Outcome.Err(UpdateError.SizeExceeded(maxBytes))
                }
                return consume(declaredLength, resp.bodyStream)
            }
        }
        return Outcome.Err(UpdateError.InvalidUrl("Exceeded maximum redirect hops."))
    }

    private suspend fun computeFileSha256Bounded(file: File, maxBytes: Long): ByteArray? {
        val digest = MessageDigest.getInstance("SHA-256")
        val buffer = ByteArray(16 * 1024)
        var total = 0L
        FileInputStream(file).use { input ->
            while (true) {
                coroutineContext.ensureActive()
                val read = input.read(buffer)
                if (read < 0) break
                if (read == 0) continue
                total += read
                if (total > maxBytes) return null
                digest.update(buffer, 0, read)
            }
        }
        return digest.digest()
    }

    private sealed interface Outcome<out T> {
        data class Ok<T>(val value: T) : Outcome<T>
        data class Err(val error: UpdateError) : Outcome<Nothing>
    }

    private inline fun <T> Outcome<T>.getOrElse(onErr: (UpdateError) -> T): T = when (this) {
        is Outcome.Ok -> value
        is Outcome.Err -> onErr(error)
    }
}

internal fun createPlatformAppUpdateManager(context: Context): AppUpdateManager =
    DirectFossUpdateManager.create(context)
