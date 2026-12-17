package dev.aura.mobile

import android.app.Application
import dev.aura.mobile.android.AndroidCrashReporter

class AuraApplication : Application() {
    override fun onCreate() {
        super.onCreate()
        AndroidCrashReporter.install(this)
    }
}
