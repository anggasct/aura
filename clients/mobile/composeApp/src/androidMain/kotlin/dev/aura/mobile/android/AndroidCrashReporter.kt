package dev.aura.mobile.android

import android.content.Context
import android.os.Build
import dev.aura.mobile.BuildConfig
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClientDiagnosticsScrubber
import dev.aura.mobile.protocol.ClientErrorReport
import dev.aura.mobile.protocol.PendingCrashStore
import java.io.File
import java.io.PrintWriter
import java.io.StringWriter
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone

object AndroidCrashReporter {
    private const val CRASH_FILE = "aura_last_crash.txt"
    const val PENDING_CRASH_JSON_FILE = "pending-crash.json"
    private const val MAX_BYTES = 16 * 1024

    fun install(context: Context) {
        val appContext = context.applicationContext
        val previous = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { thread, throwable ->
            runCatching {
                writeCrash(appContext, thread.name, throwable)
            }
            previous?.uncaughtException(thread, throwable)
        }
    }

    fun pendingCrashStore(context: Context): PendingCrashStore {
        val appContext = context.applicationContext
        return object : PendingCrashStore {
            override fun readPendingCrash(): ClientErrorReport? = readPendingCrash(appContext)
            override fun clearPendingCrash() = clearPendingCrash(appContext)
        }
    }

    fun readPendingCrash(context: Context): ClientErrorReport? =
        readPendingCrashFromDir(context.applicationContext.filesDir)

    fun clearPendingCrash(context: Context) {
        clearPendingCrashInDir(context.applicationContext.filesDir)
    }

    fun readPendingCrashFromDir(dir: File): ClientErrorReport? {
        val file = File(dir, PENDING_CRASH_JSON_FILE)
        if (!file.exists()) return null
        val text = runCatching { file.readText().trim() }.getOrElse {
            runCatching { file.delete() }
            return null
        }
        if (text.isEmpty()) {
            runCatching { file.delete() }
            return null
        }
        return runCatching {
            ClientDiagnosticsScrubber.scrubReport(
                AuraWireJson.decodeFromString(ClientErrorReport.serializer(), text),
            )
        }.getOrElse {
            runCatching { file.delete() }
            null
        }
    }

    fun clearPendingCrashInDir(dir: File) {
        runCatching {
            File(dir, PENDING_CRASH_JSON_FILE).delete()
        }
    }

    fun writePendingCrashToDir(
        dir: File,
        threadName: String,
        throwable: Throwable,
        appVersion: String = BuildConfig.VERSION_NAME,
        osVersion: String = "Android SDK ${Build.VERSION.SDK_INT}",
    ) {
        val sw = StringWriter()
        throwable.printStackTrace(PrintWriter(sw))
        val report = ClientErrorReport(
            clientPlatform = "android",
            kind = "uncaught_exception",
            severity = "fatal",
            title = "${throwable::class.simpleName ?: "Throwable"}: ${throwable.message.orEmpty()}".trim().take(240),
            message = "Uncaught exception on thread $threadName: ${throwable.message.orEmpty()}",
            component = throwable.stackTrace.firstOrNull()?.className?.substringAfterLast('.') ?: "AndroidCrashReporter",
            appVersion = appVersion,
            osVersion = osVersion,
            stackTrace = sw.toString(),
        )
        val encoded = ClientDiagnosticsScrubber.encodeBoundedReportJson(report, MAX_BYTES)
        val target = File(dir, PENDING_CRASH_JSON_FILE)
        val tmp = File(dir, "$PENDING_CRASH_JSON_FILE.tmp")
        tmp.writeText(encoded)
        runCatching {
            tmp.setReadable(false, false)
            tmp.setReadable(true, true)
            tmp.setWritable(false, false)
            tmp.setWritable(true, true)
        }
        if (!tmp.renameTo(target)) {
            target.writeText(encoded)
            tmp.delete()
        }
    }

    fun readLastCrash(context: Context): String? {
        val file = File(context.applicationContext.filesDir, CRASH_FILE)
        if (!file.exists()) return null
        return runCatching { file.readText().trim().takeIf { it.isNotEmpty() } }.getOrNull()
    }

    fun clearLastCrash(context: Context) {
        runCatching {
            File(context.applicationContext.filesDir, CRASH_FILE).delete()
        }
    }

    private fun writeCrash(context: Context, threadName: String, throwable: Throwable) {
        writePendingCrashToDir(context.filesDir, threadName, throwable)
        val sw = StringWriter()
        throwable.printStackTrace(PrintWriter(sw))
        val fmt = SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss'Z'", Locale.US).apply {
            timeZone = TimeZone.getTimeZone("UTC")
        }
        val header = ClientDiagnosticsScrubber.scrubText(
            buildString {
                append("time: ").append(fmt.format(Date())).append('\n')
                append("device: ").append(Build.MANUFACTURER).append(' ').append(Build.MODEL)
                    .append(" (SDK ").append(Build.VERSION.SDK_INT).append(")\n")
                append("thread: ").append(threadName).append('\n')
                append("---\n")
                append(sw.toString())
            },
            maxLen = MAX_BYTES,
        )
        val target = File(context.filesDir, CRASH_FILE)
        val tmp = File(context.filesDir, "$CRASH_FILE.tmp")
        tmp.writeText(header)
        if (!tmp.renameTo(target)) {
            target.writeText(header)
            tmp.delete()
        }
    }
}
