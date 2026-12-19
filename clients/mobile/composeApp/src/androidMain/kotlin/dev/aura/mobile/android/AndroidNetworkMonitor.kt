package dev.aura.mobile.android

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.util.Log
import java.util.concurrent.atomic.AtomicBoolean

class AndroidNetworkMonitor(
    context: Context,
    private val onNetworkValidated: () -> Unit,
) : AutoCloseable {
    companion object {
        private const val LOG_TAG = "AuraRealtime"
    }

    private val connectivityManager =
        context.applicationContext.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
    private val registered = AtomicBoolean(false)

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            onNetworkValidated()
        }

        override fun onCapabilitiesChanged(network: Network, networkCapabilities: NetworkCapabilities) {
            if (networkCapabilities.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)) {
                onNetworkValidated()
            }
        }
    }

    fun start() {
        val cm = connectivityManager ?: return
        if (!registered.compareAndSet(false, true)) return
        runCatching {
            cm.registerDefaultNetworkCallback(callback)
        }.onFailure { err ->
            registered.set(false)
            Log.w(LOG_TAG, "Unable to register default network callback", err)
        }
    }

    override fun close() {
        val cm = connectivityManager ?: return
        if (!registered.compareAndSet(true, false)) return
        runCatching {
            cm.unregisterNetworkCallback(callback)
        }
    }
}
