// Local ADB: keeps Android's adbd on 127.0.0.1:5555 for Covey's own Termux, so `adb devices` and `flutter run` work on the phone after a reboot without opening Wireless debugging.
package com.afzaltahir.covey

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.RemoteInput
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.provider.Settings
import android.util.Log
import rikka.shizuku.Shizuku
import java.io.File
import java.net.InetSocketAddress
import java.net.NetworkInterface
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlin.concurrent.thread

/**
 * What Shizuku's "start on boot" does, for Termux's own adb (android-tools):
 *
 * 1. Pair once: the owner opens Wireless debugging → Pair device with pairing code and types
 *    the code into Covey's notification. Covey finds the pairing port over mDNS
 *    (`_adb-tls-pairing._tcp`) and runs `adb pair`. The key is Termux's `~/.android/adbkey`,
 *    so `flutter run` in the terminal uses the same trusted key.
 * 2. Connect: turn Wireless debugging on (`adb_wifi_enabled`, needs WRITE_SECURE_SETTINGS),
 *    find its port (`_adb-tls-connect._tcp`), `adb connect`, then `adb tcpip 5555`. adbd then
 *    listens on TCP 5555 until the next reboot, also after Wi-Fi drops, and Termux's adb lists
 *    it on its own (as `emulator-5554`) or after `adb connect 127.0.0.1:5555`.
 * 3. After that first connection Covey grants itself WRITE_SECURE_SETTINGS over adb (Root and
 *    Shizuku grant it at once), so later boots turn Wireless debugging on without Settings.
 *
 * Only one question at a time: when adbd already listens on 5555, Android's own "Allow USB
 * debugging?" prompt is all it takes, so Covey then never asks for a pairing code as well.
 * It works inside Covey's Termux and never sets that up by itself: without Terminal it stays off.
 *
 * Wireless debugging needs Wi-Fi: a boot on mobile data waits for Wi-Fi. The opt-in Root
 * feature "Local ADB without Wi-Fi" starts adbd on TCP with runtime properties instead
 * (`service.adb.tcp.port`, `ctl.restart adbd`; nothing persistent is changed).
 */
internal object SelfAdb {
    const val PREF = "self_adb_enabled"
    const val PREF_ROOT_TCP = "root_feature_self_adb_tcp"
    const val STATUS = "self_adb_status"
    const val TCP_PORT = 5555
    private const val PREF_RESTORE_USB = "self_adb_restore_adb_enabled"
    private const val PREF_RESTORE_WIFI = "self_adb_restore_wifi_enabled"
    /** Covey itself put adbd on TCP (adb tcpip or the Root feature), so turning off undoes it. */
    private const val PREF_TCP_BY_COVEY = "self_adb_tcp_by_covey"
    private const val TAG = "CoveySelfAdb"
    private const val CHANNEL = "local_adb"
    private const val NOTIFICATION = 7410
    private const val CONNECT = "_adb-tls-connect._tcp"
    private const val PAIRING = "_adb-tls-pairing._tcp"
    internal const val ACTION_CODE = "com.afzaltahir.covey.LOCAL_ADB_CODE"
    internal const val CODE = "code"
    private const val SECURE = "android.permission.WRITE_SECURE_SETTINGS"
    private const val SHIZUKU_PACKAGE = "moe.shizuku.privileged.api"

    /** adb's states while Android asks the owner to allow Termux's key. */
    private val WAITING = setOf("unauthorized", "authorizing")

    private val executor = Executors.newSingleThreadExecutor { Thread(it, "covey-local-adb").apply { isDaemon = true } }
    @Volatile private var status = "Not connected yet: tap Connect now"
    @Volatile private var wifiWait: ConnectivityManager.NetworkCallback? = null

    /** Counts what the owner asked for, so a wait for an older wish ends at once. */
    private val wish = AtomicInteger(0)
    private val running = AtomicInteger(0)

    /** A notification nobody asked for comes once per app start, not at every opening. */
    @Volatile private var told = false

    private fun prefs(context: Context) = DeviceSettings.prefs(context)

    /** On, and possible: it needs Covey's Termux, which only the owner sets up. */
    fun enabled(context: Context) = prefs(context).getBoolean(PREF, false) && TermuxBootstrap.hasBase(context)

    fun canWriteSecureSettings(context: Context) =
        context.checkSelfPermission(SECURE) == PackageManager.PERMISSION_GRANTED

    /** Settings values: the switch, what happened last, and whether boots need no Settings screen. */
    fun snapshot(context: Context, rootVerified: Boolean): Map<String, Any?> = mapOf(
        PREF to enabled(context),
        STATUS to if (enabled(context)) status else "Off",
        "self_adb_available" to TermuxBootstrap.hasBase(context),
        "self_adb_boot_ready" to canWriteSecureSettings(context),
        PREF_ROOT_TCP to (rootVerified && prefs(context).getBoolean(PREF_ROOT_TCP, false)),
    )

    private fun setStatus(text: String) {
        status = text
        Log.i(TAG, text)
    }

    /**
     * Boot, package update, app start, the Settings switch and Connect now all end up here.
     * [asked]: the owner just asked for it, so it may install adb and show Android's prompt again.
     */
    fun ensureAsync(context: Context, asked: Boolean = false) {
        val app = context.applicationContext
        if (!enabled(app)) return
        // One attempt at work and one waiting behind it are enough.
        if (!asked && running.get() > 1) return
        val mine = if (asked) wish.incrementAndGet() else wish.get()
        if (asked || status == "Off" || status.startsWith("Failed")) setStatus("Connecting…")
        running.incrementAndGet()
        executor.execute {
            try {
                if (mine == wish.get()) ensure(app, mine, asked)
            } catch (e: Exception) {
                setStatus("Failed: ${e.message ?: e.javaClass.simpleName}")
            } finally {
                running.decrementAndGet()
            }
        }
    }

    private fun current(app: Context, mine: Int) = mine == wish.get() && enabled(app)

    private fun clearNotification(app: Context) =
        app.getSystemService(NotificationManager::class.java).cancel(NOTIFICATION)

    fun disableAsync(context: Context) {
        val app = context.applicationContext
        wish.incrementAndGet()
        stopWaitingForWifi(app)
        clearNotification(app)
        executor.execute {
            try {
                disable(app)
            } catch (e: Exception) {
                Log.w(TAG, "turning Local ADB off: ${e.message}")
            }
            setStatus("Off")
        }
    }

    // ---- the connection ----

    private fun ensure(app: Context, mine: Int, asked: Boolean) {
        if (!current(app, mine)) return
        if (!TermuxBootstrap.hasAdb(app)) {
            // Installing downloads packages: only when the owner asked, never at boot by itself.
            if (!asked && !TermuxBootstrap.hasAdbFile(app)) {
                setStatus("Termux's adb is missing: tap Connect now to install it")
                return
            }
            setStatus("Preparing Termux adb (android-tools)…")
            TermuxBootstrap.ensureReady(app, {}, mode = "adb")
        }
        grantSecureSettingsPrivileged(app)
        adb(app, listOf("start-server"), 20)

        if (listening(TCP_PORT)) {
            val state = awaitAllowed(app, mine, asked)
            if (state == "device") return finish(app)
            // Android's own prompt is the question now; a pairing code would be a second one.
            if (state in WAITING || !current(app, mine)) return
            Log.i(TAG, "127.0.0.1:$TCP_PORT state: ${state.ifEmpty { "not listed" }}")
        } else if (rootTcpAllowed(app)) {
            setStatus("Starting adbd on 127.0.0.1:$TCP_PORT with root…")
            rootStartTcp(app)
            if (waitListening(TCP_PORT, 10_000)) {
                val state = awaitAllowed(app, mine, asked)
                if (state == "device") return finish(app)
                if (state in WAITING || !current(app, mine)) return
            }
        }

        if (!onWifi(app)) {
            setStatus("Waiting for Wi-Fi: Wireless debugging needs it once after each reboot")
            waitForWifi(app)
            return
        }
        stopWaitingForWifi(app)

        val turnedOn = turnOnWirelessDebugging(app)
        if (!turnedOn) setStatus("Turn on Wireless debugging (Developer options); Covey connects when it appears")
        else setStatus("Looking for Wireless debugging…")
        val port = discoverOwnPort(app, CONNECT, if (turnedOn) 20_000 else 120_000) { current(app, mine) }
        if (!current(app, mine)) return
        if (port <= 0) {
            val wifiOn = Settings.Global.getInt(app.contentResolver, "adb_wifi_enabled", 0) == 1
            setStatus(
                if (turnedOn && !wifiOn) "Android turned Wireless debugging off: allow it on this Wi-Fi network once (Always allow), then Connect now"
                else "Wireless debugging was not found. Turn it on in Developer options, then Connect now",
            )
            if (!turnedOn && mayNotify(asked)) notifyTurnOn(app)
            return
        }
        val tls = "127.0.0.1:$port"
        adb(app, listOf("connect", tls), 20)
        if (devices(app)[tls] != "device") {
            adb(app, listOf("disconnect", tls), 10)
            setStatus("Pair once: Wireless debugging → Pair device with pairing code, then type the code in Covey's notification")
            if (mayNotify(asked)) notifyPair(app, null)
            return
        }
        setStatus("Switching adbd to TCP $TCP_PORT…")
        prefs(app).edit().putBoolean(PREF_TCP_BY_COVEY, true).apply()
        adb(app, listOf("-s", tls, "tcpip", "$TCP_PORT"), 20)
        adb(app, listOf("disconnect", tls), 10)
        if (!waitListening(TCP_PORT, 15_000)) {
            setStatus("adbd did not start listening on $TCP_PORT")
            return
        }
        if (awaitAllowed(app, mine, asked) != "device") return
        finish(app)
    }

    private fun mayNotify(asked: Boolean): Boolean = (asked || !told).also { told = true }

    /**
     * The state of adbd on 127.0.0.1:5555. While Android asks "Allow USB debugging?" for
     * Termux's key, waits for the answer: one tap on Always allow is enough, no pairing.
     */
    private fun awaitAllowed(app: Context, mine: Int, asked: Boolean): String {
        var state = localDeviceState(app)
        if (state !in WAITING) return state
        clearNotification(app)
        setStatus("Tap Always allow on Android's Allow USB debugging prompt")
        // A new connection shows a prompt that was dismissed earlier again.
        if (asked) localSerial(app)?.let { adb(app, listOf("-s", it, "reconnect"), 10) }
        val deadline = System.currentTimeMillis() + 180_000
        while (current(app, mine) && System.currentTimeMillis() < deadline) {
            Thread.sleep(2000)
            state = localDeviceState(app)
            if (state !in WAITING) return state
        }
        if (current(app, mine)) setStatus("Not allowed yet: tap Connect now, then Always allow on Android's prompt")
        return state
    }

    private fun finish(app: Context) {
        val serial = localSerial(app) ?: "127.0.0.1:$TCP_PORT"
        if (!canWriteSecureSettings(app)) {
            // Standard tier: the new adb connection grants the permission later boots need.
            adb(app, listOf("-s", serial, "shell", "pm", "grant", app.packageName, SECURE), 20)
        }
        val p = prefs(app)
        if (p.getBoolean(PREF_RESTORE_WIFI, false) && canWriteSecureSettings(app)) {
            // As Shizuku's TCP mode does: Wireless debugging goes off again; adbd keeps TCP 5555.
            Settings.Global.putInt(app.contentResolver, "adb_wifi_enabled", 0)
            p.edit().remove(PREF_RESTORE_WIFI).apply()
            Thread.sleep(1500)
            if (!listening(TCP_PORT)) Log.w(TAG, "adbd stopped listening on $TCP_PORT after Wireless debugging went off")
        }
        clearNotification(app)
        runCatching { startShizuku(app, serial) }.onFailure { Log.w(TAG, "starting Shizuku: ${it.message}") }
        val boot = if (canWriteSecureSettings(app)) "reconnects after reboots" else "pair again after a reboot"
        setStatus("Ready: adb devices lists $serial · $boot")
    }

    private fun disable(app: Context) {
        val p = prefs(app)
        val serial = if (TermuxBootstrap.hasAdb(app)) localSerial(app) else null
        // Only undo TCP mode Covey started: an `adb tcpip` from a computer keeps its session.
        if (serial != null && p.getBoolean(PREF_TCP_BY_COVEY, false)) adb(app, listOf("-s", serial, "usb"), 15)
        if (serial != null) adb(app, listOf("disconnect", "127.0.0.1:$TCP_PORT"), 10)
        if (canWriteSecureSettings(app)) {
            if (p.getBoolean(PREF_RESTORE_WIFI, false)) Settings.Global.putInt(app.contentResolver, "adb_wifi_enabled", 0)
            if (p.getBoolean(PREF_RESTORE_USB, false)) Settings.Global.putInt(app.contentResolver, Settings.Global.ADB_ENABLED, 0)
        }
        p.edit().remove(PREF_RESTORE_WIFI).remove(PREF_RESTORE_USB).remove(PREF_TCP_BY_COVEY).apply()
    }

    /** "device", "unauthorized", "authorizing", "offline" or "" for adbd on 127.0.0.1:5555, however adb lists it. */
    private fun localDeviceState(app: Context): String {
        var state = ""
        repeat(5) { attempt ->
            val serial = localSerial(app)
            if (serial == null) {
                if (attempt == 0) adb(app, listOf("connect", "127.0.0.1:$TCP_PORT"), 15)
            } else {
                state = devices(app)[serial].orEmpty()
                if (state == "device" || state in WAITING) return state
            }
            Thread.sleep(1000)
        }
        return state
    }

    /** `adb devices` as serial → state (`get-state` prints an error, not a state, for unauthorized). */
    private fun devices(app: Context): Map<String, String> =
        adb(app, listOf("devices"), 10).second.lines()
            .map { it.trim().split(Regex("\\s+")) }
            .filter { it.size >= 2 && it[0] != "List" && it[0] != "*" }
            .associate { it[0] to it[1] }

    /**
     * Termux's adb scans local ports 5555–5585 when its server starts and names adbd on 5555
     * `emulator-5554`; otherwise Covey connects it as 127.0.0.1:5555. Only one is kept so
     * `flutter run` sees one device.
     */
    private fun localSerial(app: Context): String? {
        val listed = devices(app)
        val emulator = "emulator-${TCP_PORT - 1}" in listed
        val loopback = "127.0.0.1:$TCP_PORT" in listed
        if (emulator && loopback) adb(app, listOf("disconnect", "127.0.0.1:$TCP_PORT"), 10)
        return when {
            emulator -> "emulator-${TCP_PORT - 1}"
            loopback -> "127.0.0.1:$TCP_PORT"
            else -> null
        }
    }

    // ---- pairing ----

    /**
     * Runs from the notification's reply: find the pairing port, then `adb pair`. Its own
     * thread, so it never waits behind a connection attempt that is still looking for
     * Wireless debugging.
     */
    internal fun pairAsync(context: Context, code: String, done: () -> Unit) {
        val app = context.applicationContext
        thread(name = "covey-local-adb-pair", isDaemon = true) {
            try {
                if (!enabled(app)) {
                    clearNotification(app)
                    return@thread
                }
                if (!TermuxBootstrap.hasAdb(app)) TermuxBootstrap.ensureReady(app, {}, mode = "adb")
                val port = discoverOwnPort(app, PAIRING, 8_000)
                if (port <= 0) {
                    notifyPair(app, "The pairing dialog was not found. Keep Pair device with pairing code open, then enter the code again.")
                    return@thread
                }
                val (exit, out) = adb(app, listOf("pair", "127.0.0.1:$port", code), 20)
                if (exit != 0 || !out.contains("Successfully paired", ignoreCase = true)) {
                    notifyPair(app, "Pairing failed: ${out.lines().lastOrNull { it.isNotBlank() }?.trim() ?: "exit $exit"}")
                    return@thread
                }
                setStatus("Paired. Connecting…")
                notify(app, "Local ADB paired", "Connecting to Wireless debugging…", emptyList())
            } catch (e: Exception) {
                notifyPair(app, "Pairing failed: ${e.message}")
                return@thread
            } finally {
                done()
            }
            ensureAsync(app, asked = true)
        }
    }

    fun startPairing(context: Context) {
        val app = context.applicationContext
        if (!enabled(app)) return
        thread(name = "covey-local-adb-pair", isDaemon = true) {
            // adbd that already listens needs no code, only Android's own prompt.
            if (listening(TCP_PORT)) ensureAsync(app, asked = true) else askForCode(app)
        }
    }

    private fun askForCode(app: Context) {
        // Wireless debugging lives in Developer options; Android shows "not available" while they
        // are off. Setting the global flag does not change that (Settings tracks it separately),
        // so the owner turns them on the usual way.
        if (Settings.Global.getInt(app.contentResolver, Settings.Global.DEVELOPMENT_SETTINGS_ENABLED, 0) == 0) {
            setStatus("Turn on Developer options first: About phone → tap Build number 7 times, then Pair with a code")
            notifyPair(app, "Turn on Developer options first (About phone → tap Build number 7 times), then open Wireless debugging → Pair device with pairing code and type its code here.")
            return
        }
        setStatus("Pair once: Wireless debugging → Pair device with pairing code, then type the code in Covey's notification")
        notifyPair(app, null)
        openWirelessDebugging(app)
    }

    // ---- Wireless debugging and the secure-settings grant ----

    private fun turnOnWirelessDebugging(app: Context): Boolean {
        if (!canWriteSecureSettings(app)) return false
        val cr = app.contentResolver
        val p = prefs(app)
        if (Settings.Global.getInt(cr, Settings.Global.ADB_ENABLED, 0) == 0) {
            Settings.Global.putInt(cr, Settings.Global.ADB_ENABLED, 1)
            p.edit().putBoolean(PREF_RESTORE_USB, true).apply()
        }
        if (Settings.Global.getInt(cr, "adb_wifi_enabled", 0) == 0) {
            Settings.Global.putInt(cr, "adb_wifi_enabled", 1)
            p.edit().putBoolean(PREF_RESTORE_WIFI, true).apply()
        }
        return true
    }

    /** Root and Shizuku grant WRITE_SECURE_SETTINGS at once; Standard waits for the first adb connection. */
    private fun grantSecureSettingsPrivileged(app: Context) {
        if (canWriteSecureSettings(app)) return
        val command = "pm grant ${app.packageName} $SECURE"
        val p = prefs(app)
        try {
            val shizuku = Shizuku.pingBinder() && Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED &&
                p.getBoolean("shizuku_enabled", true)
            if (shizuku) {
                val method = Shizuku::class.java.getDeclaredMethod(
                    "newProcess", Array<String>::class.java, Array<String>::class.java, String::class.java,
                ).apply { isAccessible = true }
                val child = method.invoke(null, arrayOf("/system/bin/sh", "-c", command), null, null) as Process
                child.waitFor(15, TimeUnit.SECONDS)
                child.destroy()
            }
        } catch (e: Exception) {
            Log.w(TAG, "Shizuku grant: ${e.message}")
        }
        if (!canWriteSecureSettings(app) && p.getBoolean("root_enabled", false)) runRoot(command, 15)
    }

    private fun rootTcpAllowed(app: Context): Boolean {
        val p = prefs(app)
        return p.getBoolean("root_enabled", false) && p.getBoolean(PREF_ROOT_TCP, false) && runRoot("id -u", 5).trim() == "0"
    }

    /** Runtime properties only: they reset at reboot, and no file or partition changes. */
    private fun rootStartTcp(app: Context) {
        val p = prefs(app)
        if (Settings.Global.getInt(app.contentResolver, Settings.Global.ADB_ENABLED, 0) == 0) {
            p.edit().putBoolean(PREF_RESTORE_USB, true).apply()
        }
        p.edit().putBoolean(PREF_TCP_BY_COVEY, true).apply()
        runRoot("settings put global adb_enabled 1; setprop service.adb.tcp.port $TCP_PORT; setprop ctl.restart adbd", 15)
    }

    private fun runRoot(script: String, seconds: Long): String {
        var child: Process? = null
        return try {
            child = ProcessBuilder("su", "-c", script).redirectErrorStream(true).start()
            if (!child.waitFor(seconds, TimeUnit.SECONDS)) "" else child.inputStream.bufferedReader().use { it.readText() }
        } catch (_: Exception) {
            ""
        } finally {
            child?.destroyForcibly()
        }
    }

    // ---- Wi-Fi ----

    private fun onWifi(app: Context): Boolean {
        val cm = app.getSystemService(ConnectivityManager::class.java)
        @Suppress("DEPRECATION")
        return cm.allNetworks.any { cm.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true }
    }

    @Synchronized
    private fun waitForWifi(app: Context) {
        if (wifiWait != null) return
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                stopWaitingForWifi(app)
                ensureAsync(app)
            }
        }
        wifiWait = callback
        cm.registerNetworkCallback(NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI).build(), callback)
    }

    @Synchronized
    private fun stopWaitingForWifi(app: Context) {
        val callback = wifiWait ?: return
        wifiWait = null
        runCatching { app.getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(callback) }
    }

    // ---- mDNS ----

    /** Blocks until a [type] service on one of this phone's addresses answers, or [timeoutMs]. */
    private fun discoverOwnPort(app: Context, type: String, timeoutMs: Long, wanted: () -> Boolean = { true }): Int {
        val nsd = app.getSystemService(NsdManager::class.java)
        val found = AtomicInteger(0)
        val latch = CountDownLatch(1)
        val queue = LinkedBlockingQueue<NsdServiceInfo>()
        val local = localAddresses()
        val listener = object : NsdManager.DiscoveryListener {
            override fun onDiscoveryStarted(serviceType: String) {}
            override fun onDiscoveryStopped(serviceType: String) {}
            override fun onStartDiscoveryFailed(serviceType: String, errorCode: Int) { latch.countDown() }
            override fun onStopDiscoveryFailed(serviceType: String, errorCode: Int) {}
            override fun onServiceFound(info: NsdServiceInfo) { queue.offer(info) }
            override fun onServiceLost(info: NsdServiceInfo) {}
        }
        // Resolve one at a time: older Android refuses a second resolve while one is running.
        val resolver = thread(name = "covey-local-adb-mdns", isDaemon = true) {
            while (found.get() == 0) {
                val info = try { queue.poll(500, TimeUnit.MILLISECONDS) } catch (_: InterruptedException) { return@thread } ?: continue
                val resolved = CountDownLatch(1)
                @Suppress("DEPRECATION")
                nsd.resolveService(info, object : NsdManager.ResolveListener {
                    override fun onResolveFailed(info: NsdServiceInfo, errorCode: Int) { resolved.countDown() }
                    override fun onServiceResolved(info: NsdServiceInfo) {
                        @Suppress("DEPRECATION")
                        val host = info.host?.hostAddress
                        if (host != null && host in local && listening(info.port)) {
                            found.compareAndSet(0, info.port)
                            latch.countDown()
                        }
                        resolved.countDown()
                    }
                })
                try { resolved.await(3, TimeUnit.SECONDS) } catch (_: InterruptedException) { return@thread }
            }
        }
        try {
            nsd.discoverServices(type, NsdManager.PROTOCOL_DNS_SD, listener)
            val deadline = System.currentTimeMillis() + timeoutMs
            while (wanted() && System.currentTimeMillis() < deadline && !latch.await(500, TimeUnit.MILLISECONDS)) { /* waiting */ }
        } finally {
            runCatching { nsd.stopServiceDiscovery(listener) }
            resolver.interrupt()
        }
        return found.get()
    }

    private fun localAddresses(): Set<String> = runCatching {
        NetworkInterface.getNetworkInterfaces().asSequence()
            .flatMap { it.inetAddresses.asSequence() }
            .mapNotNull { it.hostAddress?.substringBefore('%') }
            .toSet()
    }.getOrDefault(emptySet())

    private fun listening(port: Int): Boolean = try {
        Socket().use { it.connect(InetSocketAddress("127.0.0.1", port), 500); true }
    } catch (_: Exception) {
        false
    }

    private fun waitListening(port: Int, timeoutMs: Long): Boolean {
        val deadline = System.currentTimeMillis() + timeoutMs
        while (System.currentTimeMillis() < deadline) {
            if (listening(port)) return true
            Thread.sleep(500)
        }
        return false
    }

    // ---- Termux adb ----

    /** Runs Termux's adb with the terminal's own environment, so it shares `~/.android/adbkey` and the server. */
    private fun adb(app: Context, args: List<String>, seconds: Long): Pair<Int, String> {
        val pb = adbProcess(app, args) ?: return -1 to "Termux adb is not installed"
        // A file, not a pipe: `start-server` leaves a daemon that could hold a pipe open.
        val output = File.createTempFile("covey-adb", ".txt", app.cacheDir)
        pb.redirectErrorStream(true).redirectOutput(output)
        return try {
            val child = pb.start()
            val exited = child.waitFor(seconds, TimeUnit.SECONDS)
            if (!exited) child.destroyForcibly()
            val text = output.readText()
            Log.d(TAG, "adb ${args.joinToString(" ")} → ${text.trim().take(300)}")
            (if (exited) child.exitValue() else -1) to text
        } finally {
            output.delete()
        }
    }

    /** Termux's adb with [args] and the terminal's environment, or null when android-tools is missing. */
    private fun adbProcess(app: Context, args: List<String>): ProcessBuilder? {
        val prefix = TermuxPaths.prefix(app)
        val home = TermuxPaths.home(app)
        val binary = File(prefix, "bin/adb")
        if (!binary.canExecute()) return null
        val tmp = File(prefix, "tmp").apply { mkdirs() }
        val pb = ProcessBuilder(listOf(binary.path) + args)
        pb.directory(home)
        pb.environment().apply {
            remove("LD_LIBRARY_PATH")
            put("HOME", home.path)
            put("PREFIX", prefix.path)
            put("TMPDIR", tmp.path)
            put("TERMUX__PREFIX", prefix.path)
            put("TERMUX__HOME", home.path)
            put("PATH", "${prefix.path}/bin:/system/bin")
            put("LANG", "en_US.UTF-8")
            listOf("libtermux-exec-ld-preload.so", "libtermux-exec.so")
                .map { File(prefix, "lib/$it") }.firstOrNull { it.isFile }
                ?.let { put("LD_PRELOAD", it.path) } ?: remove("LD_PRELOAD")
        }
        return pb
    }

    // ---- what Local ADB lends to the rest of Covey ----

    /**
     * Runs [script] as Android's shell user over Local ADB (`adb shell`), so `shudo` works
     * in Standard mode too, or null when Local ADB is off or not connected.
     */
    fun shellProcess(context: Context, script: String): Process? {
        val app = context.applicationContext
        if (!enabled(app) || !TermuxBootstrap.hasAdb(app) || !listening(TCP_PORT)) return null
        val serial = localSerial(app) ?: return null
        if (devices(app)[serial] != "device") return null
        return adbProcess(app, listOf("-s", serial, "shell", script))?.start()
    }

    /**
     * Shizuku's own "start on boot" needs root or Wireless debugging; Local ADB already holds
     * an adb connection, so it starts an installed Shizuku that is not running, as the
     * `adb shell …/libshizuku.so` command in Shizuku's guide does.
     */
    private fun startShizuku(app: Context, serial: String) {
        val installed = try {
            app.packageManager.getPackageInfo(SHIZUKU_PACKAGE, 0); true
        } catch (_: PackageManager.NameNotFoundException) {
            false
        }
        val running = try { Shizuku.pingBinder() } catch (_: Exception) { false }
        if (!installed || running) return
        val script = "d=\$(dirname \"\$(pm path $SHIZUKU_PACKAGE | head -1 | cut -d: -f2)\"); " +
            "for f in \"\$d\"/lib/*/libshizuku.so; do [ -x \"\$f\" ] && exec \"\$f\"; done; exit 1"
        val (exit, out) = adb(app, listOf("-s", serial, "shell", script), 30)
        Log.i(TAG, "started Shizuku over Local ADB: exit $exit ${out.trim().lines().lastOrNull().orEmpty()}")
    }

    // ---- notifications ----

    private fun openWirelessDebugging(app: Context) {
        val intent = Intent(Settings.ACTION_APPLICATION_DEVELOPMENT_SETTINGS)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            .putExtra(":settings:fragment_args_key", "toggle_adb_wireless")
        runCatching { app.startActivity(intent) }
    }

    private fun settingsAction(app: Context, label: String): Notification.Action {
        val intent = Intent(Settings.ACTION_APPLICATION_DEVELOPMENT_SETTINGS)
            .putExtra(":settings:fragment_args_key", "toggle_adb_wireless")
        val pending = PendingIntent.getActivity(app, 1, intent, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        return Notification.Action.Builder(null, label, pending).build()
    }

    private fun notifyPair(app: Context, problem: String?) {
        val reply = Intent(app, SelfAdbReceiver::class.java).setAction(ACTION_CODE)
        // The system adds the typed code, so this intent must be mutable; it is explicit.
        val pending = PendingIntent.getBroadcast(app, 2, reply, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE)
        val enter = Notification.Action.Builder(null, "Enter pairing code", pending)
            .addRemoteInput(RemoteInput.Builder(CODE).setLabel("6-digit pairing code").build())
            .build()
        val text = problem ?: "Wireless debugging → Pair device with pairing code. Keep that dialog open and type its code here."
        notify(app, "Pair Local ADB", text, listOf(enter, settingsAction(app, "Open Wireless debugging")))
    }

    private fun notifyTurnOn(app: Context) {
        notify(app, "Local ADB", "Turn on Wireless debugging once; Covey switches adbd to 127.0.0.1:$TCP_PORT.",
            listOf(settingsAction(app, "Open Wireless debugging")))
    }

    private fun notify(app: Context, title: String, text: String, actions: List<Notification.Action>) {
        if (Build.VERSION.SDK_INT >= 33 &&
            app.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) return
        val nm = app.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Local ADB", NotificationManager.IMPORTANCE_HIGH))
        val builder = Notification.Builder(app, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle(title)
            .setContentText(text)
            .setStyle(Notification.BigTextStyle().bigText(text))
            .setOnlyAlertOnce(true)
        actions.forEach { builder.addAction(it) }
        nm.notify(NOTIFICATION, builder.build())
    }
}

/** The pairing code typed into the Local ADB notification. */
class SelfAdbReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != SelfAdb.ACTION_CODE) return
        val code = RemoteInput.getResultsFromIntent(intent)?.getCharSequence(SelfAdb.CODE)
            ?.toString()?.filter { it.isDigit() }.orEmpty()
        if (code.isEmpty()) return
        val pending = goAsync()
        SelfAdb.pairAsync(context, code) { pending.finish() }
    }
}
