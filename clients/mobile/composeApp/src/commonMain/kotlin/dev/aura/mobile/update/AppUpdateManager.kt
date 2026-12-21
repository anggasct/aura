package dev.aura.mobile.update

data class AppUpdateInfo(
    val versionCode: Int,
    val versionName: String,
    val tag: String,
    val apkFilename: String,
    val apkUrl: String,
    val sha256: String,
    val signingCertSha256: String,
    val pubDate: String,
    val notes: String,
)

data class AppUpdateProgress(
    val bytesDownloaded: Long,
    val totalBytes: Long?,
) {
    val fraction: Float?
        get() {
            val total = totalBytes ?: return null
            if (total <= 0L) return null
            return (bytesDownloaded.toDouble() / total.toDouble()).toFloat().coerceIn(0f, 1f)
        }
}

sealed interface UpdateError {
    val code: String
    val message: String

    data object Unsupported : UpdateError {
        override val code: String = "update_unsupported"
        override val message: String = "In-app updates are not enabled for this distribution build."
    }

    data class InvalidUrl(
        override val message: String,
    ) : UpdateError {
        override val code: String = "update_invalid_url"
    }

    data class NetworkError(
        override val message: String,
    ) : UpdateError {
        override val code: String = "update_network_error"
    }

    data class InvalidManifest(
        override val message: String,
    ) : UpdateError {
        override val code: String = "update_invalid_manifest"
    }

    data class NotNewer(
        val currentVersionCode: Int,
        val remoteVersionCode: Int,
    ) : UpdateError {
        override val code: String = "update_not_newer"
        override val message: String =
            "Release version code $remoteVersionCode is not newer than installed version code $currentVersionCode."
    }

    data class DowngradeRejected(
        val currentVersionCode: Int,
        val remoteVersionCode: Int,
    ) : UpdateError {
        override val code: String = "update_downgrade_rejected"
        override val message: String =
            "Rejected downgrade from installed version code $currentVersionCode to $remoteVersionCode."
    }

    data class InvalidFilename(
        val filename: String,
    ) : UpdateError {
        override val code: String = "update_invalid_filename"
        override val message: String = "Rejected unsafe update filename."
    }

    data class SizeExceeded(
        val maxBytes: Long,
    ) : UpdateError {
        override val code: String = "update_size_exceeded"
        override val message: String = "Update package exceeded maximum allowed size of ${maxBytes / (1024L * 1024L)} MiB."
    }

    data class DigestMismatch(
        override val message: String,
    ) : UpdateError {
        override val code: String = "update_digest_mismatch"
    }

    data class SignatureMismatch(
        override val message: String,
    ) : UpdateError {
        override val code: String = "update_signature_mismatch"
    }

    data class InstallError(
        override val message: String,
    ) : UpdateError {
        override val code: String = "update_install_error"
    }
}

sealed interface AppUpdateResult {
    data object UpToDate : AppUpdateResult
    data class Available(val info: AppUpdateInfo) : AppUpdateResult
    data class Downloaded(val info: AppUpdateInfo, val localPath: String) : AppUpdateResult
    data class Installed(val info: AppUpdateInfo) : AppUpdateResult
    data class Failure(val error: UpdateError) : AppUpdateResult
}

enum class AppUpdatePhase {
    IDLE,
    CHECKING,
    UP_TO_DATE,
    AVAILABLE,
    DOWNLOADING,
    READY_TO_INSTALL,
    ERROR,
}

data class AppUpdateUiState(
    val supported: Boolean = false,
    val currentVersionName: String = "",
    val currentVersionCode: Int = 0,
    val phase: AppUpdatePhase = AppUpdatePhase.IDLE,
    val availableUpdate: AppUpdateInfo? = null,
    val downloadProgress: AppUpdateProgress? = null,
    val verifiedLocalPath: String? = null,
    val errorCode: String? = null,
    val errorMessage: String? = null,
)

interface AppUpdateManager {
    val isSupported: Boolean
    val currentVersionCode: Int
    val currentVersionName: String

    suspend fun checkForUpdate(): AppUpdateResult

    suspend fun downloadAndVerify(
        info: AppUpdateInfo,
        onProgress: (AppUpdateProgress) -> Unit = {},
    ): AppUpdateResult

    suspend fun launchInstall(
        info: AppUpdateInfo,
        verifiedLocalPath: String,
    ): AppUpdateResult
}

object UnsupportedAppUpdateManager : AppUpdateManager {
    override val isSupported: Boolean = false
    override val currentVersionCode: Int = 0
    override val currentVersionName: String = ""

    override suspend fun checkForUpdate(): AppUpdateResult = AppUpdateResult.Failure(UpdateError.Unsupported)

    override suspend fun downloadAndVerify(
        info: AppUpdateInfo,
        onProgress: (AppUpdateProgress) -> Unit,
    ): AppUpdateResult = AppUpdateResult.Failure(UpdateError.Unsupported)

    override suspend fun launchInstall(
        info: AppUpdateInfo,
        verifiedLocalPath: String,
    ): AppUpdateResult = AppUpdateResult.Failure(UpdateError.Unsupported)
}
