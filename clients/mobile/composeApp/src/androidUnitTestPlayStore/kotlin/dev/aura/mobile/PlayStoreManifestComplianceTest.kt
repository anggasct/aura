package dev.aura.mobile

import dev.aura.mobile.update.AppUpdateInfo
import dev.aura.mobile.update.AppUpdateResult
import dev.aura.mobile.update.NoOpAppUpdateManager
import dev.aura.mobile.update.UpdateError
import kotlinx.coroutines.test.runTest
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertTrue

class PlayStoreManifestComplianceTest {

    @Test
    fun playStoreBuildConfigDisablesSelfUpdate() {
        assertFalse(BuildConfig.ALLOW_SELF_UPDATE)
        assertFalse(BuildConfig.SUPPORTS_RESTRICTED_TELEPHONY)
    }

    @Test
    fun playStoreShipsNoOpUpdateManagerAndExcludesDirectFossUpdaterClasses() = runTest {
        assertFalse(NoOpAppUpdateManager.isSupported)

        val checkResult = assertIs<AppUpdateResult.Failure>(NoOpAppUpdateManager.checkForUpdate())
        assertIs<UpdateError.Unsupported>(checkResult.error)

        val sampleInfo = AppUpdateInfo(
            versionCode = 99,
            versionName = "1.0.0",
            tag = "v1.0.0",
            apkFilename = "aura-mobile-directFoss.apk",
            apkUrl = "https://github.com/anggasct/aura/releases/download/v1.0.0/aura-mobile-directFoss.apk",
            sha256 = "a".repeat(64),
            signingCertSha256 = "b".repeat(64),
            pubDate = "2026-12-20T00:00:00Z",
            notes = "",
        )
        val downloadResult = assertIs<AppUpdateResult.Failure>(NoOpAppUpdateManager.downloadAndVerify(sampleInfo))
        assertIs<UpdateError.Unsupported>(downloadResult.error)

        val installResult = assertIs<AppUpdateResult.Failure>(
            NoOpAppUpdateManager.launchInstall(sampleInfo, "/tmp/aura-mobile-directFoss.apk"),
        )
        assertIs<UpdateError.Unsupported>(installResult.error)

        assertFailsWith<ClassNotFoundException> {
            Class.forName("dev.aura.mobile.update.DirectFossUpdateManager")
        }
        assertFailsWith<ClassNotFoundException> {
            Class.forName("dev.aura.mobile.update.DirectFossUpdateFileProvider")
        }
    }

    @Test
    fun mergedPlayStoreManifestContainsZeroRequestInstallPackagesPermissions() {
        val projectDir = File(System.getProperty("user.dir") ?: ".").canonicalFile
        val mergedManifest = File(
            projectDir,
            "build/intermediates/merged_manifests/playStoreDebug/processPlayStoreDebugManifest/AndroidManifest.xml",
        )
        assertTrue(
            mergedManifest.isFile,
            "Merged playStoreDebug AndroidManifest.xml must exist at ${mergedManifest.path}",
        )

        val rawText = mergedManifest.readText()
        assertFalse(
            rawText.contains("REQUEST_INSTALL_PACKAGES"),
            "playStore merged manifest must contain zero REQUEST_INSTALL_PACKAGES occurrences",
        )
        assertFalse(
            rawText.contains("DirectFossUpdateFileProvider"),
            "playStore merged manifest must not declare DirectFossUpdateFileProvider",
        )
        assertFalse(
            rawText.contains(".updateprovider"),
            "playStore merged manifest must not declare self-update provider authority",
        )

        val doc = DocumentBuilderFactory.newInstance().apply {
            isNamespaceAware = true
        }.newDocumentBuilder().parse(mergedManifest)
        val permissionNodes = doc.getElementsByTagName("uses-permission")
        var requestInstallCount = 0
        for (i in 0 until permissionNodes.length) {
            val attrs = permissionNodes.item(i).attributes ?: continue
            val nameAttr = attrs.getNamedItemNS("http://schemas.android.com/apk/res/android", "name")
                ?: attrs.getNamedItem("android:name")
            if (nameAttr?.nodeValue == "android.permission.REQUEST_INSTALL_PACKAGES") {
                requestInstallCount++
            }
        }
        assertEquals(0, requestInstallCount)
    }

    @Test
    fun sharedAndroidMainManifestContainsZeroRequestInstallPackagesPermissions() {
        val projectDir = File(System.getProperty("user.dir") ?: ".").canonicalFile
        val mainManifest = File(projectDir, "src/androidMain/AndroidManifest.xml")
        assertTrue(mainManifest.isFile, "Expected androidMain AndroidManifest.xml at ${mainManifest.path}")
        val rawText = mainManifest.readText()
        assertFalse(
            rawText.contains("REQUEST_INSTALL_PACKAGES"),
            "androidMain AndroidManifest.xml must never declare REQUEST_INSTALL_PACKAGES",
        )
    }
}
