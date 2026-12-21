package dev.aura.mobile.update

object NoOpAppUpdateManager : AppUpdateManager {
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

fun createPlatformAppUpdateManager(): AppUpdateManager = NoOpAppUpdateManager
