// Holds a partial wake lock while Wake on demand has the phone awake, or while "Stay reachable offline" serves a LAN without internet.
package com.afzaltahir.covey

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.PowerManager
import android.util.Log

/**
 * The CPU stays awake for one of two reasons:
 *
 * - `wake`: the agent printed {"relay_awake":true}. A push, the app or a connection woke it, and
 *   it lets the phone doze again after five idle minutes ({"relay_awake":false}).
 * - `offline`: the user turned on "Stay reachable offline", a LAN link is up and no network has
 *   working internet, so no push could wake the phone. With internet the phone dozes and push
 *   wakes it as usual.
 *
 * Android honours a partial wake lock in Doze for an app running a foreground service (the
 * background service here), so no Root or Shizuku is needed; vendor battery managers can still
 * stop the service unless Covey is set to Unrestricted.
 */
internal object KeepAwake {
    const val PREF = "keep_awake_offline"
    private const val TAG = "Covey.Awake"

    private var appContext: Context? = null
    private var lock: PowerManager.WakeLock? = null
    private var callback: ConnectivityManager.NetworkCallback? = null
    private var relayAwake = false
    private var lanUp = false
    @Volatile private var internet = true

    fun enabled(context: Context): Boolean =
        context.getSharedPreferences("covey-settings", Context.MODE_PRIVATE).getBoolean(PREF, false)

    /** Starts watching for internet; the background service calls this while it runs. */
    @Synchronized
    fun start(context: Context) {
        val app = context.applicationContext
        appContext = app
        if (callback != null) return
        val cm = app.getSystemService(ConnectivityManager::class.java) ?: return
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                setInternet(caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED))
            }
            override fun onLost(network: Network) { setInternet(false) }
        }
        internet = cm.getNetworkCapabilities(cm.activeNetwork)
            ?.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) == true
        runCatching { cm.registerDefaultNetworkCallback(cb) }
            .onSuccess { callback = cb }
            .onFailure { Log.w(TAG, "cannot watch the default network", it) }
        apply()
    }

    @Synchronized
    fun stop(context: Context) {
        callback?.let { cb ->
            runCatching { context.applicationContext.getSystemService(ConnectivityManager::class.java)?.unregisterNetworkCallback(cb) }
        }
        callback = null
        relayAwake = false
        apply()
    }

    @Synchronized
    private fun setInternet(value: Boolean) {
        if (internet == value) return
        internet = value
        apply()
    }

    /** The agent's {"relay_awake":…} line. */
    @Synchronized
    fun relayAwake(value: Boolean) {
        if (relayAwake == value) return
        relayAwake = value
        apply()
    }

    /** LanCoordinator found (or lost) a link to listen on. */
    @Synchronized
    fun lanAvailable(context: Context, value: Boolean) {
        if (appContext == null) appContext = context.applicationContext
        if (lanUp == value) return
        lanUp = value
        apply()
    }

    /** The setting changed. */
    @Synchronized
    fun settingChanged() = apply()

    /** Why the lock is held, for Settings and tests: "wake", "offline" or "". */
    @Synchronized
    fun reason(): String = keepAwakeReason(relayAwake, callback != null && appContext?.let(::enabled) == true, lanUp, internet)

    private fun apply() {
        val context = appContext ?: return
        val why = reason()
        val l = lock ?: context.getSystemService(PowerManager::class.java)
            ?.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "covey:keep-awake")
            ?.also { it.setReferenceCounted(false); lock = it }
            ?: return
        if (why.isNotEmpty() && !l.isHeld) {
            l.acquire()
            Log.i(TAG, "holding the CPU awake ($why)")
        } else if (why.isEmpty() && l.isHeld) {
            l.release()
            Log.i(TAG, "released the CPU")
        }
    }
}

/** Which reason, if any, keeps the CPU awake. */
internal fun keepAwakeReason(relayAwake: Boolean, offlineSetting: Boolean, lanUp: Boolean, internet: Boolean): String = when {
    relayAwake -> "wake"
    offlineSetting && lanUp && !internet -> "offline"
    else -> ""
}
