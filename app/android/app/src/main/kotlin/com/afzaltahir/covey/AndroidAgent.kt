package com.afzaltahir.covey

import android.content.Context

/** The agent and its network adapters outlive the activity while a holder needs them. */
internal class AndroidAgent private constructor(context: Context) {
    companion object {
        private var instance: AndroidAgent? = null
        var screenChanged: ((Map<String, Any?>) -> Unit)? = null
        @Volatile var directEnvironment: (() -> Map<String, String>)? = null

        fun get(context: Context): AndroidAgent =
            instance ?: AndroidAgent(context.applicationContext).also { instance = it }
    }

    private val battery = BatterySnapshot(context)
    private val documents = DocumentsGateway(context)
    private val tailnet = AndroidTailnet.coordinator(context)
    val wireguard = WireguardCoordinator(context)
    val lan = LanCoordinator(
        context,
        {
            documents.environment() + directEnvironment?.invoke().orEmpty() + mapOf(
                "COVEY_SYNCTHING_BINARY" to GoBinaryManager.resolve(context, "sync").absolutePath,
                "TMPDIR" to context.cacheDir.absolutePath,
            ) + softwareEnvironment(context)
        },
        { tailnet.enabled() || wireguard.enabled() },
        ::networkChanged,
    )

    /** Lets the agent report this app's version and serve its APK to paired phones. */
    private fun softwareEnvironment(context: Context): Map<String, String> = runCatching {
        val info = context.packageManager.getPackageInfo(context.packageName, 0)
        val app = context.applicationInfo
        mapOf(
            "COVEY_APP_VERSION" to info.versionName.orEmpty(),
            "COVEY_APP_CODE" to info.longVersionCode.toString(),
            "COVEY_ABIS" to android.os.Build.SUPPORTED_ABIS.joinToString(","),
        ) + if (app.splitSourceDirs.isNullOrEmpty()) mapOf("COVEY_APP_PACKAGE" to app.sourceDir) else emptyMap()
    }.getOrDefault(emptyMap())

    private fun directNetwork(network: Map<String, Any?>): Boolean {
        val iface = network["interface"] as? String ?: ""
        return network["kind"] in setOf("hotspot", "wifi_direct") ||
            iface.startsWith("ap") || iface.startsWith("swlan") || iface.startsWith("p2p")
    }

    private fun networkChanged(value: Map<String, Any?>) {
        @Suppress("UNCHECKED_CAST")
        val network = value["network"] as? Map<String, Any?>
        val direct = network?.let(::directNetwork) == true
        val overlay = if (direct) lan.networks().firstOrNull { it["kind"] == "wifi" } ?: network else network
        val extraDirect = if (direct) network else lan.networks().firstOrNull(::directNetwork)
        val receiver = if (value["state"] == "disabled") "" else "127.0.0.1:8731"
        tailnet.network(overlay, receiver, extraDirect)
        wireguard.network(overlay, receiver)
        screenChanged?.invoke(value)
    }

    private val appContext = context.applicationContext
    private val holders = mutableSetOf<String>()
    private var dozing = false
    private var overlaysHeld: Boolean? = null

    init {
        val main = android.os.Handler(android.os.Looper.getMainLooper())
        lan.dozingChanged = { value ->
            // Reported from the agent's stderr reader; the coordinators run on the main thread.
            main.post {
                synchronized(this) {
                    if (dozing != value) {
                        dozing = value
                        applyHolders()
                    }
                }
                if (value) BackgroundService.scheduleIdleCheck(appContext)
            }
        }
        lan.busyChanged = { value ->
            BackgroundService.onAgentBusy(appContext, value)
        }
    }

    /**
     * Keeps the agent and its network adapters running without a visible
     * activity while any holder (Terminal tabs, the background service)
     * needs them.
     */
    @Synchronized
    fun keepAlive(holder: String, value: Boolean) {
        val before = holders.isNotEmpty()
        if (value) holders.add(holder) else holders.remove(holder)
        if (before != holders.isNotEmpty()) lan.terminalActive(holders.isNotEmpty())
        applyHolders()
    }

    /**
     * App Tailscale (tsnet) and WireGuard send keepalives that wake the radio. While wake on
     * demand has the agent dozing (no session open on any transport), only an open terminal
     * tab keeps them up; LAN discovery stays on and a push wake brings them back.
     */
    private fun applyHolders() {
        val overlays = "terminal" in holders || (holders.isNotEmpty() && !dozing)
        if (overlaysHeld == overlays) return
        overlaysHeld = overlays
        tailnet.terminalActive(overlays)
        wireguard.terminalActive(overlays)
    }
}
