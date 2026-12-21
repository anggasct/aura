package dev.aura.mobile.update

import android.content.Context
import dev.aura.mobile.BuildConfig

object NoOpAppUpdateManager : AppUpdateManager {
    override val isSupported: Boolean = false
    override val currentVersionCode: Int = BuildConfig.VERSION_CODE
    override val currentVersionName: String = BuildConfig.VERSION_NAME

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

internal fun createPlatformAppUpdateManager(context: Context): AppUpdateManager {
    context.applicationContext
    return NoOpAppUpdateManager
}
