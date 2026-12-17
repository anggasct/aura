package dev.aura.mobile.android

import android.content.Context
import android.os.Build
import java.io.File
import java.io.PrintWriter
import java.io.StringWriter
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone

object AndroidCrashReporter {
    private const val CRASH_FILE = "aura_last_crash.txt"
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
        val sw = StringWriter()
        throwable.printStackTrace(PrintWriter(sw))
        val fmt = SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss'Z'", Locale.US).apply {
            timeZone = TimeZone.getTimeZone("UTC")
        }
        val header = buildString {
            append("time: ").append(fmt.format(Date())).append('\n')
            append("device: ").append(Build.MANUFACTURER).append(' ').append(Build.MODEL)
                .append(" (SDK ").append(Build.VERSION.SDK_INT).append(")\n")
            append("thread: ").append(threadName).append('\n')
            append("---\n")
            append(sw.toString())
        }.take(MAX_BYTES)
        val target = File(context.filesDir, CRASH_FILE)
        val tmp = File(context.filesDir, "$CRASH_FILE.tmp")
        tmp.writeText(header)
        if (!tmp.renameTo(target)) {
            target.writeText(header)
            tmp.delete()
        }
    }
}
