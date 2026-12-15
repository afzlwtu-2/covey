// Holds a partial wake lock while Wake on demand has the phone awake, while "Stay reachable offline" serves a LAN without internet, or (with Wi-Fi locks) while Covey moves data over a LAN link.
package com.afzaltahir.covey

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.TrafficStats
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.os.Process
import android.os.SystemClock
import android.util.Log

/**
 * The CPU stays awake for one of two reasons:
 *
 * - `wake`: the agent printed {"relay_awake":true}. A push, the app or a connection woke it, and
 *   it lets the phone doze again after five idle minutes ({"relay_awake":false}).
 * - `offline`: the user turned on "Stay reachable offline", a LAN link is up and no network has
 *   working internet, so no push could wake the phone. With internet the phone dozes and push
 *   wakes it as usual.
 * - `transfer`: a LAN link is up and Covey's own traffic (this app's UID: agent, terminal,
 *   transfers) runs above [TRANSFER_START_BPS]. Wi-Fi power saving then sleeps the radio
 *   between beacons, which measured 158–237 ms round trips and a few hundred KB/s on a phone
 *   that is a Wi-Fi client, so Wi-Fi locks (low latency, and high performance where Android
 *   still honours it) are held with the CPU until the traffic stays below
 *   [TRANSFER_STOP_BPS] for [TRANSFER_HOLD_MS].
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
    private var transfer = false
    private var wifiLocks: List<WifiManager.WifiLock> = emptyList()
    private val sampler = Handler(Looper.getMainLooper())
    private var sampling = false
    private var lastBytes = -1L
    private var lastAt = 0L
    private var quietSince = 0L

    fun enabled(context: Context): Boolean =
        DeviceSettings.prefs(context).getBoolean(PREF, false)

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
        stopSampling()
        apply()
    }

    fun hasInternet(): Boolean = internet

    @Synchronized
    fun isTransferBusy(): Boolean = transfer

    @Synchronized
    private fun setInternet(value: Boolean) {
        if (internet == value) return
        internet = value
        apply()
        if (value) appContext?.let { BackgroundService.scheduleIdleCheck(it, 2_000L) }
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
        if (value) startSampling() else stopSampling()
        apply()
    }

    private val sample = object : Runnable {
        override fun run() {
            synchronized(this@KeepAwake) {
                if (!sampling) return
                val now = SystemClock.elapsedRealtime()
                val uid = Process.myUid()
                val rx = TrafficStats.getUidRxBytes(uid)
                val tx = TrafficStats.getUidTxBytes(uid)
                val bytes = if (rx < 0 || tx < 0) -1L else rx + tx
                if (bytes >= 0 && lastBytes >= 0 && now > lastAt) {
                    val bps = (bytes - lastBytes) * 1000 / (now - lastAt)
                    quietSince = if (bps >= TRANSFER_STOP_BPS) 0L else if (quietSince == 0L) now else quietSince
                    val next = transferBusy(transfer, bps, now, quietSince)
                    if (next != transfer) {
                        transfer = next
                        Log.i(TAG, if (next) "LAN transfer: holding Wi-Fi and CPU awake ($bps B/s)" else "LAN transfer ended")
                        apply()
                        if (!next) appContext?.let { BackgroundService.scheduleIdleCheck(it, 2_000L) }
                    }
                }
                lastBytes = bytes
                lastAt = now
                sampler.postDelayed(this, SAMPLE_MS)
            }
        }
    }

    private fun startSampling() {
        if (sampling) return
        sampling = true
        lastBytes = -1L
        sampler.post(sample)
    }

    private fun stopSampling() {
        sampling = false
        sampler.removeCallbacks(sample)
        transfer = false
        quietSince = 0L
    }

    /** The setting changed. */
    @Synchronized
    fun settingChanged() {
        apply()
        appContext?.let { BackgroundService.sync(it) }
    }

    /** Why the lock is held, for Settings and tests: "wake", "offline" or "". */
    @Synchronized
    fun reason(): String = keepAwakeReason(relayAwake, callback != null && appContext?.let(::enabled) == true, lanUp, internet, transfer)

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
        applyWifi(context, transfer && lanUp)
    }

    private fun applyWifi(context: Context, hold: Boolean) {
        if (hold && wifiLocks.isEmpty()) {
            val wifi = context.getSystemService(WifiManager::class.java) ?: return
            val modes = buildList {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) add(WifiManager.WIFI_MODE_FULL_LOW_LATENCY)
                @Suppress("DEPRECATION") add(WifiManager.WIFI_MODE_FULL_HIGH_PERF)
            }
            wifiLocks = modes.mapNotNull { mode ->
                runCatching { wifi.createWifiLock(mode, "covey:lan-transfer").apply { setReferenceCounted(false); acquire() } }.getOrNull()
            }
        } else if (!hold && wifiLocks.isNotEmpty()) {
            wifiLocks.forEach { runCatching { if (it.isHeld) it.release() } }
            wifiLocks = emptyList()
        }
    }
}

/** Which reason, if any, keeps the CPU awake. */
internal fun keepAwakeReason(relayAwake: Boolean, offlineSetting: Boolean, lanUp: Boolean, internet: Boolean, transfer: Boolean = false): String = when {
    relayAwake -> "wake"
    offlineSetting && lanUp && !internet -> "offline"
    transfer && lanUp -> "transfer"
    else -> ""
}

/** Covey's own traffic that starts a LAN transfer hold (bytes per second, both directions). */
internal const val TRANSFER_START_BPS = 256L * 1024
/** Below this the transfer counts as quiet. */
internal const val TRANSFER_STOP_BPS = 32L * 1024
/** A transfer hold ends after this much quiet time. */
internal const val TRANSFER_HOLD_MS = 10_000L
internal const val SAMPLE_MS = 2_000L

/**
 * Whether a LAN transfer hold applies after a sample of [bps]: it starts at the first busy
 * sample (a transfer needs the radio awake from its start) and ends once traffic stayed below
 * [TRANSFER_STOP_BPS] for [TRANSFER_HOLD_MS] since [quietSince] (0 = not quiet yet).
 */
internal fun transferBusy(holding: Boolean, bps: Long, now: Long, quietSince: Long): Boolean = when {
    bps >= TRANSFER_START_BPS -> true
    !holding -> false
    bps >= TRANSFER_STOP_BPS -> true
    quietSince == 0L -> true
    else -> now - quietSince < TRANSFER_HOLD_MS
}
