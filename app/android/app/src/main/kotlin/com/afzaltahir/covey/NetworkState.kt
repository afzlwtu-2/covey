package com.afzaltahir.covey

// Publishes whether Android's default network is metered (STATE/metered.json) for the Covey agent, which updates coding-agent CLIs only on unmetered networks.

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import java.io.File

/**
 * Android decides "metered" (NET_CAPABILITY_NOT_METERED): Wi-Fi is unmetered unless the owner
 * marked it metered in Wi-Fi settings or its router says so (a phone hotspot does), mobile data
 * is metered. The same in the Root, Shizuku and Standard tiers: an ordinary default-network
 * callback, no location permission and no SSID. The agent reads the file when it plans an
 * update; the callback costs no wakeups of its own.
 */
internal object NetworkState {
    private var callback: ConnectivityManager.NetworkCallback? = null

    @Synchronized
    fun start(context: Context) {
        if (callback != null) return
        val app = context.applicationContext
        val cm = app.getSystemService(ConnectivityManager::class.java) ?: return
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) = write(app, caps)
            override fun onLost(network: Network) = write(app, null)
        }
        try {
            cm.registerDefaultNetworkCallback(cb)
            callback = cb
        } catch (_: Exception) {
        }
        write(app, cm.activeNetwork?.let { cm.getNetworkCapabilities(it) })
    }

    private fun write(context: Context, caps: NetworkCapabilities?) {
        val state = meteredJson(
            online = caps != null,
            notMetered = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED) == true,
            wifi = caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true,
            ethernet = caps?.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) == true,
            cellular = caps?.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) == true,
            at = System.currentTimeMillis(),
        )
        try {
            val dir = CoreRuntime.stateDir(context)
            val tmp = File(dir, ".metered.json.tmp")
            tmp.writeText(state)
            tmp.renameTo(File(dir, "metered.json"))
        } catch (_: Exception) {
        }
    }
}

/**
 * The agent's view of the default network (internal/toolupdate network_android.go). No network
 * is metered: nothing may download.
 */
internal fun meteredJson(
    online: Boolean,
    notMetered: Boolean,
    wifi: Boolean,
    ethernet: Boolean,
    cellular: Boolean,
    at: Long,
): String {
    val metered = !online || !notMetered
    return """{"online":$online,"metered":$metered,"wifi":$wifi,"ethernet":$ethernet,"cellular":$cellular,"at":$at}"""
}
