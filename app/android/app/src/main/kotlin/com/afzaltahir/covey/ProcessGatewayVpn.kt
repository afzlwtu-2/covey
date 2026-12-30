/** Opt-in userspace gateway for Covey's own Android UID, with protected upstream sockets. */
package com.afzaltahir.covey

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.LocalServerSocket
import android.net.LocalSocket
import android.net.Network
import android.net.NetworkCapabilities
import android.net.VpnService
import android.os.ParcelFileDescriptor
import android.os.Process as AndroidProcess
import android.system.Os
import android.provider.Settings
import androidx.core.content.ContextCompat
import java.io.File
import java.util.UUID
import java.util.concurrent.Executors

class ProcessGatewayVpn : VpnService() {
    companion object {
        const val START = "dev.covey.gateway.START"
        const val STOP = "dev.covey.gateway.STOP"
        const val REQUEST = 421
        private const val CHANNEL = "process-gateway"
        private const val NOTIFICATION = 28141

        @Volatile var active = false
            private set
        @Volatile var error: String? = null
            private set

        @Volatile private var wanted = false
        @Volatile private var instance: ProcessGatewayVpn? = null

        fun start(context: Context) {
            error = null
            wanted = true
            ContextCompat.startForegroundService(context, Intent(context, ProcessGatewayVpn::class.java).setAction(START))
        }

        fun stop(context: Context) {
            // One still on its way ends itself (see BackgroundService.end).
            wanted = false
            if (instance != null) context.startService(Intent(context, ProcessGatewayVpn::class.java).setAction(STOP))
        }
    }

    private var worker = Executors.newSingleThreadExecutor()
    @Volatile private var lastStart = 0
    @Volatile private var closed = false
    private var accepting: LocalServerSocket? = null
    @Volatile private var lifetime: LocalSocket? = null
    private var tun: ParcelFileDescriptor? = null
    @Volatile private var forwarder: Process? = null
    private var underlying: Network? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        instance = this
        lastStart = startId
        if (intent?.action != START) {
            closeGateway()
            stopSelf(startId)
            return START_NOT_STICKY
        }
        val manager = getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(CHANNEL, "Covey process gateway", NotificationManager.IMPORTANCE_LOW))
        val stop = PendingIntent.getService(this, 0,
            Intent(this, ProcessGatewayVpn::class.java).setAction(STOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        startForeground(NOTIFICATION, Notification.Builder(this, CHANNEL)
            .setContentTitle("Covey VPN")
            .setContentText("Routing Covey and Termux traffic")
            .setSmallIcon(android.R.drawable.stat_sys_upload)
            .setOngoing(true)
            .addAction(Notification.Action.Builder(null, "Stop", stop).build())
            .build())
        if (!wanted) {
            closeGateway()
            stopSelf(startId)
            return START_NOT_STICKY
        }
        if (accepting == null && !active) {
            try {
                setup()
            } catch (e: Exception) {
                error = if (e.message == "Cannot create interface") {
                    "Android could not create the VPN interface. Use the process proxy or try the VPN again after restarting Android."
                } else {
                    e.message ?: "Could not start the Covey VPN."
                }
                stopSelf(startId)
            }
        }
        return START_NOT_STICKY
    }

    private fun setup() {
        val connectivity = getSystemService(ConnectivityManager::class.java)
        val network = connectivity.activeNetwork
        check(connectivity.getNetworkCapabilities(network)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) != true) {
            "Disconnect the current VPN before starting Covey VPN."
        }
        underlying = network
        // A start right after a stop reuses this service, whose earlier gateway was closed.
        closed = false
        if (worker.isShutdown) worker = Executors.newSingleThreadExecutor()
        val state = CoreRuntime.stateDir(this)
        val binary = GoBinaryManager.resolve(this, "wg")
        check(binary.canExecute()) { "The Covey VPN binary is unavailable." }
        val socketName = "covey-gateway-" + UUID.randomUUID().toString()
        val server = LocalServerSocket(socketName)
        accepting = server
        val builder = Builder()
            .setSession("Covey and Termux")
            .setMtu(1500)
            .addAllowedApplication(packageName)
            .addAddress("198.18.0.1", 32)
            .addAddress("fd4c:6f76:6579::1", 128)
            .addRoute("0.0.0.0", 0)
            .addRoute("::", 0)
        // Leave DNS on Android's default network so Wi-Fi and hotspot changes retain its resolver.
        val device = builder.establish() ?: throw IllegalStateException("Android did not grant the Covey VPN.")
        tun = device
        network?.let { setUnderlyingNetworks(arrayOf(it)) }
        val child = ProcessBuilder(binary.absolutePath, "gateway-vpn", state.absolutePath, "@$socketName")
            .redirectOutput(File("/dev/null"))
            .redirectError(File("/dev/null"))
            .start()
        forwarder = child

        worker.execute {
            try {
                while (!closed && child.isAlive) {
                    val socket = server.accept()
                    if (!handle(socket, device)) socket.close()
                }
            } catch (_: Exception) {
                // Closing either endpoint wakes accept on shutdown.
            } finally {
                if (!closed && forwarder === child) stopSelf(lastStart)
            }
        }
        Thread({
            val exit = child.waitFor()
            if (!closed && forwarder === child) {
                if (exit != 0) error = "The Covey VPN stopped. Open Process network to retry."
                runCatching { server.close() }
                stopSelf(lastStart)
            }
        }, "covey-vpn-exit").start()
    }

    private fun handle(socket: LocalSocket, device: ParcelFileDescriptor): Boolean {
        if (socket.peerCredentials.uid != AndroidProcess.myUid()) return false
        socket.soTimeout = 1500
        return runCatching {
            when (socket.inputStream.read()) {
                'T'.code -> {
                    if (lifetime != null) return false
                    socket.setFileDescriptorsForSend(arrayOf(device.fileDescriptor))
                    socket.outputStream.write('Y'.code)
                    socket.setFileDescriptorsForSend(null)
                    // The native worker closes its copy of the TUN when this socket closes,
                    // including if Android kills the service without an onDestroy callback.
                    lifetime = socket
                    active = true
                    true
                }
                'P'.code -> {
                    val files = socket.ancillaryFileDescriptors.orEmpty()
                    try {
                        val protected = files.singleOrNull()?.let { fd ->
                            ParcelFileDescriptor.dup(fd).use { copy ->
                                if (!protect(copy.fd)) {
                                    false
                                } else {
                                    // Explicitly bind the protected socket to an ordinary Android
                                    // network. This also records the network for ingress routing.
                                    val selected = physicalNetwork()
                                    if (selected == null) {
                                        false
                                    } else {
                                        selected.bindSocket(copy.fileDescriptor)
                                        if (selected != underlying) {
                                            underlying = selected
                                            setUnderlyingNetworks(arrayOf(selected))
                                        }
                                        true
                                    }
                                }
                            }
                        } ?: false
                        socket.outputStream.write(if (protected) 'Y'.code else 'N'.code)
                    } finally {
                        files.forEach { runCatching { Os.close(it) } }
                    }
                    false
                }
                else -> false
            }
        }.getOrDefault(false)
    }

    @Suppress("DEPRECATION") // Includes ordinary networks underneath the active per-app VPN.
    private fun physicalNetwork(): Network? {
        val manager = getSystemService(ConnectivityManager::class.java)
        val networks = manager.allNetworks.filter {
            manager.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == false
        }
        val current = manager.activeNetwork
        return current?.takeIf(networks::contains)
            ?: underlying?.takeIf(networks::contains)
            ?: networks.firstOrNull { manager.getNetworkCapabilities(it)?.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) == true }
            ?: networks.firstOrNull()
    }

    override fun onRevoke() {
        closeGateway()
        stopSelf()
    }

    private fun closeGateway() {
        closed = true
        active = false
        runCatching { accepting?.close() }
        runCatching { lifetime?.close() }
        runCatching { forwarder?.destroy() }
        runCatching { tun?.close() }
        accepting = null
        lifetime = null
        forwarder = null
        tun = null
        worker.shutdownNow()
    }

    override fun onDestroy() {
        if (instance === this) instance = null
        closeGateway()
        stopForeground(STOP_FOREGROUND_REMOVE)
        super.onDestroy()
    }
}

object ProcessGatewayRoot {
    private val worker = Executors.newSingleThreadExecutor()
    private const val MARKER = "network-root-uid"

    private fun bootStamp(context: Context) = Settings.Global.getInt(
        context.contentResolver, Settings.Global.BOOT_COUNT, -1,
    ).toString()

    fun active(context: Context) = runCatching {
        File(CoreRuntime.stateDir(context), MARKER).readText() == bootStamp(context)
    }.getOrDefault(false)

    fun apply(context: Context, settings: DeviceSettings, enabled: Boolean, callback: (String?) -> Unit) {
        worker.execute {
            val message = if (!settings.verifyRootEnabled(forceRefresh = true)) {
                "Turn on Root access in Settings to change the app firewall."
            } else {
                runCatching {
                    val state = CoreRuntime.stateDir(context)
                    val uid = AndroidProcess.myUid().toString()
                    fun quoted(s: String) = "'" + s.replace("'", "'\\''") + "'"
                    val args = listOf(GoBinaryManager.resolve(context, "core").absolutePath, "--state", state.absolutePath,
                        "network-process", "root", uid, if (enabled) "on" else "off")
                    val child = ProcessBuilder("su", "-c", "exec " + args.joinToString(" ", transform = ::quoted))
                        .redirectErrorStream(true).start()
                    check(child.waitFor(30, java.util.concurrent.TimeUnit.SECONDS)) {
                        child.destroyForcibly()
                        "The app firewall didn't respond."
                    }
                    check(child.exitValue() == 0) { "Android refused the app firewall rules." }
                    File(state, MARKER).let { if (enabled) it.writeText(bootStamp(context)) else it.delete() }
                }.exceptionOrNull()?.message
            }
            callback(message)
        }
    }
}
