@file:OptIn(kotlin.experimental.ExperimentalNativeApi::class, kotlinx.cinterop.ExperimentalForeignApi::class)

package dev.aura.mobile.ios

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClientDiagnosticsScrubber
import dev.aura.mobile.protocol.ClientErrorReport
import dev.aura.mobile.protocol.PendingCrashStore
import platform.Foundation.NSApplicationSupportDirectory
import platform.Foundation.NSFileManager
import platform.Foundation.NSString
import platform.Foundation.NSURL
import platform.Foundation.NSUTF8StringEncoding
import platform.Foundation.NSUserDomainMask
import platform.Foundation.stringWithContentsOfFile
import platform.Foundation.writeToFile
import platform.UIKit.UIDevice

object IosCrashReporter : PendingCrashStore {
    private const val PENDING_CRASH_JSON_FILE = "pending-crash.json"
    private const val MAX_BYTES = 16 * 1024

    fun install(appVersion: String = "0.1.0") {
        setUnhandledExceptionHook { throwable ->
            runCatching {
                writePendingCrash(throwable, appVersion)
            }
        }
    }

    private fun pendingCrashPath(): String? {
        val fm = NSFileManager.defaultManager
        val baseUrl: NSURL = fm.URLForDirectory(
            directory = NSApplicationSupportDirectory,
            inDomain = NSUserDomainMask,
            appropriateForURL = null,
            create = true,
            error = null,
        ) ?: return null
        val dirPath = baseUrl.path ?: return null
        return "$dirPath/$PENDING_CRASH_JSON_FILE"
    }

    private fun writePendingCrash(throwable: Throwable, appVersion: String) {
        val path = pendingCrashPath() ?: return
        val osVersion = "${UIDevice.currentDevice.systemName} ${UIDevice.currentDevice.systemVersion}"
        val report = ClientDiagnosticsScrubber.scrubReport(
            ClientErrorReport(
                clientPlatform = "ios",
                kind = "uncaught_exception",
                severity = "fatal",
                title = "${throwable::class.simpleName ?: "Throwable"}: ${throwable.message.orEmpty()}".trim().take(240),
                message = "Unhandled Kotlin/Native exception: ${throwable.message.orEmpty()}",
                component = "IosCrashReporter",
                appVersion = appVersion,
                osVersion = osVersion,
                stackTrace = throwable.stackTraceToString(),
            ),
        )
        val encoded = AuraWireJson.encodeToString(ClientErrorReport.serializer(), report).take(MAX_BYTES)
        @Suppress("CAST_NEVER_SUCCEEDS")
        (encoded as NSString).writeToFile(
            path = path,
            atomically = true,
            encoding = NSUTF8StringEncoding,
            error = null,
        )
    }

    override fun readPendingCrash(): ClientErrorReport? {
        val path = pendingCrashPath() ?: return null
        if (!NSFileManager.defaultManager.fileExistsAtPath(path)) return null
        val raw = NSString.stringWithContentsOfFile(path, encoding = NSUTF8StringEncoding, error = null)
            ?.trim()
            ?.takeIf { it.isNotEmpty() }
            ?: return null
        return runCatching {
            ClientDiagnosticsScrubber.scrubReport(
                AuraWireJson.decodeFromString(ClientErrorReport.serializer(), raw),
            )
        }.getOrNull()
    }

    override fun clearPendingCrash() {
        val path = pendingCrashPath() ?: return
        runCatching {
            NSFileManager.defaultManager.removeItemAtPath(path, error = null)
        }
    }
}
