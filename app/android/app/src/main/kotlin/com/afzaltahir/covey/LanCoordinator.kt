package com.afzaltahir.covey

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import org.json.JSONObject
import java.io.File
import java.net.Inet4Address
import java.net.NetworkInterface
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/**
 * Whether [LanCoordinator] should wait briefly before stopping the running agent after UI
 * visibility and background holders both drop. A short grace bridges the async handoff from
 * MainActivity.onStop() to BackgroundService.onStartCommand() as well as brief app switches
 * (OAuth browser, pickers, permission dialogs), while an explicit Settings disable stops at once.
 */
internal fun shouldDelayAgentStop(
    agentEnabled: Boolean,
    visible: Boolean,
    terminalActive: Boolean,
    hasActiveProcess: Boolean,
): Boolean = agentEnabled && !visible && !terminalActive && hasActiveProcess

/** Keeps the LAN listener on the best available link while the app or Terminal service is active. */
class LanCoordinator(
    private val context: Context,
    private val documentsEnvironment: () -> Map<String, String> = { emptyMap() },
    private val overlayEnabled: () -> Boolean = { false },
    private val event: (Map<String, Any?>) -> Unit
) {
    private val cm = context.getSystemService(ConnectivityManager::class.java)
    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()
    private val prefs = context.getSharedPreferences("covey-lan", Context.MODE_PRIVATE)
    private val wifi = context.getSystemService(WifiManager::class.java)
    private val lock = wifi.createMulticastLock("Covey visible discovery").apply { setReferenceCounted(false) }

    /** Wake on demand: the main agent reports {"relay_dozing":true|false} on stderr, and
     *  {"relay_connected":"<relay>"}, which ends a push wake lock, and {"relay_awake":…},
     *  which holds the CPU while the agent is awake (KeepAwake). */
    @Volatile var dozingChanged: ((Boolean) -> Unit)? = null
    @Volatile var busyChanged: ((Boolean) -> Unit)? = null

    private fun agentLine(line: String, agent: Process? = null) {
        if (line.startsWith("{\"hub_device_key\":") && agent != null) {
            // The credential store's device key, unwrapped from the Android Keystore (HubKeystore).
            Thread {
                runCatching {
                    val answer = HubKeystore.answer(context).toByteArray()
                    synchronized(agent) {
                        agent.outputStream.write(answer)
                        agent.outputStream.flush()
                    }
                    answer.fill(0)
                }
            }.start()
            return
        }
        if (line.startsWith("{\"uid_traffic\":") && agent != null) {
            // The agent's hourly traffic sample: only the app can read its UID's counts.
            val uid = android.os.Process.myUid()
            val rx = android.net.TrafficStats.getUidRxBytes(uid)
            val tx = android.net.TrafficStats.getUidTxBytes(uid)
            if (rx >= 0 && tx >= 0) runCatching {
                synchronized(agent) {
                    agent.outputStream.write("{\"uid_rx\":$rx,\"uid_tx\":$tx}\n".toByteArray())
                    agent.outputStream.flush()
                }
            }
            return
        }
        if (line.startsWith("{\"relay_connected\":")) PushWake.relayConnected()
        if (line.startsWith("{\"relay_awake\":")) KeepAwake.relayAwake(line.contains("true"))
        if (line.startsWith("{\"agent_busy\":")) {
            busyChanged?.invoke(line.contains("true"))
            return
        }
        if (!line.startsWith("{\"relay_dozing\":")) return
        dozingChanged?.invoke(line.contains("true"))
    }
    private var visible = false
    private var terminalActive = false
    private var pendingHideStop: Runnable? = null
    @Volatile private var staleRetries = 0
    private var initialized = false
    private var watching = false
    private var tetheringWatcher: AutoCloseable? = null
    @Volatile private var tetheredWifi = emptySet<String>()
    // Interfaces Android reports as tethered by this phone: the Android 16
    // callback and the tether-state broadcast each keep their own last report.
    @Volatile private var tetheredByCallback = emptySet<String>()
    @Volatile private var tetheredByBroadcast = emptySet<String>()
    // Interfaces with a local address that the phone did not join (no Android network owns
    // them): links it hosts. Some phones (the Vivo V50 on Android 16) report no tethering to
    // apps at all, so this is what finds their hotspot.
    @Volatile private var hostedByScan = emptySet<String>()
    private val tethered: Set<String> get() = tetheredByCallback + tetheredByBroadcast + hostedByScan
    private var apReceiver: android.content.BroadcastReceiver? = null
    // Nothing reliable announces a hotspot turning on, so the scan repeats while watching.
    private val scanTick = object : Runnable {
        override fun run() {
            if (!watching) return
            rescanHosted()
            main.postDelayed(this, HOSTED_SCAN_MS)
        }
    }

    /** Re-reads the local interfaces; a hosted link that appeared or went away moves the agent. */
    private fun rescanHosted() {
        val now = unjoinedLocalInterfaces(networks())
        if (now != hostedByScan) {
            hostedByScan = now
            refresh(tetheringChanged = true)
        }
    }
    // The direct listener this coordinator started on a second hosted link.
    @Volatile private var hostedDirectSig = ""
    private var tetherReceiver: android.content.BroadcastReceiver? = null
    private var restartDelayMs = RESTART_MIN_MS
    private var signature = ""
    @Volatile private var generation = 0
    @Volatile private var child: Process? = null
    @Volatile private var directChild: Process? = null
    @Volatile private var directSig: String = ""
    @Volatile private var directGeneration = 0
    @Volatile private var currentState: String = "idle"
    @Volatile private var currentEndpoint: String = ""
    @Volatile private var currentSelected: Map<String, Any?>? = null
    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) { main.post { refresh() } }
        override fun onLost(network: Network) { main.post { refresh() } }
        override fun onLinkPropertiesChanged(network: Network, properties: LinkProperties) { main.post { refresh() } }
        override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) { main.post { refresh() } }
    }

    fun networks(): List<Map<String, Any?>> {
        val hotspots = tetheredWifi
        val list = cm.allNetworks.mapNotNull { network ->
            val caps = cm.getNetworkCapabilities(network) ?: return@mapNotNull null
            val wifiNet = caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
            val ethernet = caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
            if ((!wifiNet && !ethernet) || caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return@mapNotNull null
            val link = cm.getLinkProperties(network) ?: return@mapNotNull null
            val iface = link.interfaceName ?: return@mapNotNull null
            val address = link.linkAddresses.firstOrNull { it.address is Inet4Address && it.address.isSiteLocalAddress } ?: return@mapNotNull null
            val ssid = if (wifiNet) wifiSsid(caps, address.address) else null
            val kind = if (wifiNet) androidLanKind(iface, hotspots, registeredWifi = true) else androidLanKind(iface, hotspots) ?: "usb_net"
            // The default gateway, for the agent's LAN guesses: apps cannot read
            // /proc/net/route or netlink, and a laptop hotspot is reachable at its gateway.
            val gateway = link.routes.firstOrNull { it.isDefaultRoute && it.gateway is Inet4Address }
                ?.gateway?.hostAddress
            mapOf("interface" to iface, "cidr" to "${address.address.hostAddress}/${address.prefixLength}",
                "network_handle" to network.networkHandle.toString(),
                "kind" to kind) +
                (if (ssid != null) mapOf("ssid" to ssid) else emptyMap()) +
                (if (gateway != null) mapOf("gateway" to gateway) else emptyMap())
        }.toMutableList()
        // Detect local hotspot / Wi-Fi Direct group-owner interfaces that Android ConnectivityManager may not register as TRANSPORT_WIFI.
        try {
            val existing = list.map { "${it["interface"]}:${it["cidr"]}" }.toSet()
            val ifaces = NetworkInterface.getNetworkInterfaces()
            while (ifaces != null && ifaces.hasMoreElements()) {
                val iface = ifaces.nextElement()
                if (!iface.isUp || iface.isLoopback) continue
                val name = iface.name ?: continue
                // Not a network the phone joined (those came from ConnectivityManager above), so a
                // wlan here is its own hotspot or Wi-Fi Direct group.
                val kind = androidLanKind(name, hotspots)?.let { if (it == "wifi") "hotspot" else it }
                    ?: if (name in tethered) "tether" else continue
                for (la in iface.interfaceAddresses) {
                    val addr = la.address
                    if (addr is Inet4Address && addr.isSiteLocalAddress) {
                        val cidr = "${addr.hostAddress}/${la.networkPrefixLength}"
                        if ("$name:$cidr" !in existing) {
                            list.add(mapOf(
                                "interface" to name,
                                "cidr" to cidr,
                                "network_handle" to "",
                                "kind" to kind
                            ))
                        }
                    }
                }
            }
        } catch (_: Exception) { /* restricted netlink on some Android builds */ }
        return list
    }

    /** The background service starts the agent itself when Android restarted Covey without
     *  its window (after a reboot, an update or a crash); before, the agent waited for the
     *  app screen and the phone stayed unreachable. */
    fun activateIfNeeded() {
        if (!initialized) activate(null)
    }

    fun activate(saved: Map<String, Any?>?) {
        initialized = true
        // Keep the link the app last used when it is still up.
        if (prefs.getString("policy", null) == null && saved != null) {
            val current = networks().firstOrNull { it["cidr"] == saved["cidr"] && it["interface"] == saved["interface"] }
            if (current != null) use(current)
        }
        refresh()
    }

    /** The joined Wi-Fi's name, when location access lets Android report it (all tiers). */
    private fun wifiSsid(caps: NetworkCapabilities, address: java.net.InetAddress): String? {
        if (Build.VERSION.SDK_INT >= 29) {
            cleanWifiSsid((caps.transportInfo as? android.net.wifi.WifiInfo)?.ssid)?.let { return it }
        }
        // Android 12+ redacts the name from getNetworkCapabilities(); the station's
        // connection info still has it when the app holds location access.
        return try {
            @Suppress("DEPRECATION")
            val info = wifi.connectionInfo ?: return null
            @Suppress("DEPRECATION")
            val ip = info.ipAddress
            val bytes = byteArrayOf(ip.toByte(), (ip shr 8).toByte(), (ip shr 16).toByte(), (ip shr 24).toByte())
            if (bytes.contentEquals(address.address)) cleanWifiSsid(info.ssid) else null
        } catch (_: SecurityException) {
            null
        }
    }

    private fun isDirectSubInterface(iface: String, kind: String): Boolean {
        return kind == "hotspot" || kind == "wifi_direct" ||
            iface.startsWith("ap") || iface.startsWith("swlan") || iface.startsWith("p2p")
    }

    private fun isDirectSubInterface(obj: JSONObject): Boolean =
        isDirectSubInterface(obj.optString("interface"), obj.optString("kind"))

    /** Listens on [selected] while it is up; a direct link or a pick in Links calls this. */
    fun use(selected: Map<String, Any?>) {
        val reqHandle = selected["network_handle"] as? String
        val actual = networks().firstOrNull {
            (reqHandle.isNullOrEmpty() || it["network_handle"] == reqHandle) &&
            it["cidr"] == selected["cidr"] &&
            it["interface"] == selected["interface"]
        } ?: error("Network changed; select the current network again")
        // A joined direct group is a real ConnectivityManager Wi-Fi network on the
        // station interface, so remember that the peer hosts it: the policy then
        // survives Stop, the link keeps its direct label, and resumable pulls can
        // still bind to the Android network handle.
        val direct = selected["direct"] == true
        val value = actual +
            if (direct) {
                mapOf("direct" to true, "kind" to (selected["kind"] as? String ?: "wifi_direct"))
            } else {
                emptyMap()
            }
        val nextObj = JSONObject(value)
        val editor = prefs.edit()
        if (isDirectSubInterface(nextObj)) {
            val prevStr = prefs.getString("policy", null)
            if (!prevStr.isNullOrBlank()) {
                try {
                    val prevObj = JSONObject(prevStr)
                    if (!isDirectSubInterface(prevObj)) {
                        editor.putString("prev_policy", prevStr)
                    }
                } catch (_: Exception) {}
            }
        } else {
            editor.remove("prev_policy")
        }
        editor.putString("policy", nextObj.toString()).apply()
        refresh()
    }

    fun restorePreviousPolicy() {
        val prevStr = prefs.getString("prev_policy", null)
        if (!prevStr.isNullOrBlank()) {
            prefs.edit().putString("policy", prevStr).remove("prev_policy").apply()
            refresh()
            return
        }
        val curStr = prefs.getString("policy", null)
        if (!curStr.isNullOrBlank()) {
            try {
                if (isDirectSubInterface(JSONObject(curStr))) {
                    prefs.edit().remove("policy").apply()
                    refresh()
                }
            } catch (_: Exception) {}
        }
    }

    fun refreshExports() { stopReceiver(); refresh() }
    fun refreshOverlays() { refresh() }

    fun forceRestart() {
        stopReceiver()
        stopDirectListener()
        refresh()
    }

    fun statusSnapshot(): Map<String, Any?> = mapOf(
        "running" to (child?.isAlive == true),
        "direct_running" to (directChild?.isAlive == true),
        "state" to currentState,
        "endpoint" to currentEndpoint,
        "network" to currentSelected,
        "direct_sig" to directSig,
    )

    fun allPhysicalInterfaces(): List<Map<String, Any?>> {
        val list = mutableListOf<Map<String, Any?>>()
        val seen = mutableSetOf<String>()
        val hotspots = tetheredWifi
        for (network in cm.allNetworks) {
            val caps = cm.getNetworkCapabilities(network) ?: continue
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) continue
            val link = cm.getLinkProperties(network) ?: continue
            val iface = link.interfaceName ?: continue
            val kind = when {
                caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ->
                    androidLanKind(iface, hotspots, registeredWifi = true)
                caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> {
                    // Ignore carrier IMS / VoLTE / MMS / XCAP signalling PDNs that stay up
                    // in the background even when Mobile Data is turned off.
                    if (!caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) ||
                        !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_RESTRICTED) ||
                        caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_IMS)) {
                        continue
                    }
                    "cellular"
                }
                caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "usb_net"
                else -> continue
            }
            val addr = link.linkAddresses.firstOrNull {
                it.address is Inet4Address && !it.address.isLoopbackAddress
            } ?: link.linkAddresses.firstOrNull {
                !it.address.isLoopbackAddress && !it.address.isLinkLocalAddress
            }
            val cidr = if (addr != null) {
                "${addr.address.hostAddress?.substringBefore('%')}/${addr.prefixLength}"
            } else {
                ""
            }
            val key = "$kind:$iface:$cidr"
            if (!seen.add(key)) continue
            list.add(mapOf(
                "kind" to kind,
                "interface" to iface,
                "cidr" to cidr,
                "network_handle" to network.networkHandle.toString(),
                "has_internet" to caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET),
                "connected" to true,
            ))
        }
        try {
            val ifaces = NetworkInterface.getNetworkInterfaces()
            while (ifaces != null && ifaces.hasMoreElements()) {
                val iface = ifaces.nextElement()
                if (!iface.isUp || iface.isLoopback) continue
                val name = iface.name ?: continue
                val kind = androidLanKind(name, hotspots) ?: continue
                if (kind == "wifi") continue
                for (la in iface.interfaceAddresses) {
                    val addr = la.address
                    if (addr is Inet4Address && !addr.isLoopbackAddress) {
                        val cidr = "${addr.hostAddress}/${la.networkPrefixLength}"
                        val key = "$kind:$name:$cidr"
                        if (seen.add(key)) {
                            list.add(mapOf(
                                "kind" to kind,
                                "interface" to name,
                                "cidr" to cidr,
                                "network_handle" to "",
                                "has_internet" to false,
                                "connected" to true,
                            ))
                        }
                    }
                }
            }
        } catch (_: Exception) {}
        return list
    }

    @Synchronized
    fun startDirectListener(iface: String, cidr: String, port: Int = 8731) {
        if (!agentEnabled()) return
        val next = "$iface:$cidr:$port"
        if (next == directSig) return
        stopDirectListener()
        directSig = next
        val owner = directGeneration
        main.post { updateDiscoveryLock() }
        worker.execute {
            try {
                if (owner != directGeneration) return@execute
                val binary = GoBinaryManager.resolve(context, "core")
                check(binary.canExecute()) { "Bundled direct-link agent unavailable" }
                if (GoBinaryManager.verboseEnabled(context)) {
                    android.util.Log.d("Covey.Lan", "startDirectListener ${binary.path} iface=$iface cidr=$cidr port=$port")
                }
                val args = listOf(binary.path, "agent", "--defer-migrations", "--termux-home-files", "--state", File(context.filesDir, "covey").path,
                    "--interface", iface, "--lan-cidr", cidr, "--port", port.toString(), "--loopback-port", "-1")
                val builder = ProcessBuilder(args).redirectErrorStream(false)
                builder.environment().putAll(documentsEnvironment())
                builder.environment()["COVEY_NATIVE_LIB_DIR"] = context.applicationInfo.nativeLibraryDir
                builder.environment()["COVEY_DIRECT_AGENT"] = "1"
                builder.environment()["COVEY_SYNC_INTERFACE"] = iface
                builder.environment()["COVEY_SYNC_CIDR"] = cidr
                androidLanKind(iface, tetheredWifi)?.let { builder.environment()["COVEY_SYNC_KIND"] = it }
                val p = builder.start()
                synchronized(this) {
                    if (owner != directGeneration) {
                        p.destroyForcibly()
                        return@execute
                    }
                    directChild = p
                }
                Thread { try { p.inputStream.bufferedReader().use { r -> while (r.readLine() != null) {} } } catch (_: Exception) {} }.start()
                Thread {
                    try { p.errorStream.bufferedReader().use { r -> while (r.readLine() != null) {} } } catch (_: Exception) {}
                    try { p.waitFor() } catch (_: Exception) {}
                    clearDirectListener(owner)
                }.start()
            } catch (_: Exception) {
                clearDirectListener(owner)
            }
        }
    }

    @Synchronized
    private fun clearDirectListener(owner: Int) {
        if (owner != directGeneration) return
        directSig = ""
        directChild = null
        main.post { updateDiscoveryLock() }
    }

    @Synchronized
    fun stopDirectListener() {
        directGeneration++
        directSig = ""
        main.post { updateDiscoveryLock() }
        val p = directChild ?: return
        directChild = null
        worker.execute {
            try { p.destroy(); if (!p.waitFor(2, TimeUnit.SECONDS)) p.destroyForcibly() } catch (_: Exception) {}
        }
    }

    /** Ensures the local agent is running when the UI needs chat.sock (e.g. cold open or recovery). */
    fun ensureRunning() {
        if (Looper.myLooper() != main.looper) {
            main.post { ensureRunning() }
            return
        }
        cancelHideStop()
        if (!agentEnabled()) return
        initialized = true
        val alive = try { child?.isAlive == true } catch (_: Exception) { false }
        if (!alive && signature.isNotEmpty()) {
            signature = ""
        }
        refresh()
    }

    private fun cancelHideStop() {
        pendingHideStop?.let { main.removeCallbacks(it) }
        pendingHideStop = null
    }

    private fun scheduleHideStop() {
        if (pendingHideStop != null) return
        val task = Runnable {
            pendingHideStop = null
            if ((!visible && !terminalActive) || !agentEnabled()) {
                stopReceiver()
                serveSecondHostedLink(null)
                KeepAwake.lanAvailable(context, false)
            }
        }
        pendingHideStop = task
        main.postDelayed(task, HIDE_STOP_DELAY_MS)
    }

    fun visible(value: Boolean) {
        visible = value
        if (value) cancelHideStop()
        updateWatch()
        updateDiscoveryLock()
    }

    fun terminalActive(value: Boolean) {
        terminalActive = value
        if (value) cancelHideStop()
        updateWatch()
        updateDiscoveryLock()
    }

    private fun updateWatch() {
        val needed = visible || terminalActive
        if (needed && !watching) {
            cm.registerNetworkCallback(NetworkRequest.Builder()
                .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET).build(), callback)
            watching = true
            if (Build.VERSION.SDK_INT >= 36) {
                tetheringWatcher = AndroidWifiTethering.watch(context) { wifiIfaces, allIfaces ->
                    if (wifiIfaces != tetheredWifi || allIfaces != tetheredByCallback) {
                        tetheredWifi = wifiIfaces
                        tetheredByCallback = allIfaces
                        refresh(tetheringChanged = true)
                    }
                }
            }
            apReceiver = object : android.content.BroadcastReceiver() {
                override fun onReceive(c: Context?, intent: android.content.Intent?) {
                    // The address comes a moment after the state; look now and again shortly.
                    main.post { rescanHosted() }
                    main.postDelayed({ if (watching) rescanHosted() }, 2_000L)
                }
            }.also {
                try {
                    context.registerReceiver(it, android.content.IntentFilter("android.net.wifi.WIFI_AP_STATE_CHANGED"))
                } catch (_: Exception) {}
            }
            hostedByScan = unjoinedLocalInterfaces(networks())
            main.removeCallbacks(scanTick)
            main.postDelayed(scanTick, HOSTED_SCAN_MS)
            // Android's sticky tether-state broadcast lists the active tethered
            // interfaces on every version; Android 16 also has the callback above.
            tetherReceiver = object : android.content.BroadcastReceiver() {
                override fun onReceive(c: Context?, intent: android.content.Intent?) {
                    val now = tetheredFromBroadcast(intent)
                    main.post {
                        if (now != tetheredByBroadcast) {
                            tetheredByBroadcast = now
                            refresh(tetheringChanged = true)
                        }
                    }
                }
            }.also {
                try {
                    tetheredByBroadcast = tetheredFromBroadcast(
                        context.registerReceiver(it, android.content.IntentFilter("android.net.conn.TETHER_STATE_CHANGED")))
                } catch (_: Exception) {}
            }
        } else if (!needed && watching) {
            cm.unregisterNetworkCallback(callback)
            tetheringWatcher?.close()
            tetheringWatcher = null
            tetherReceiver?.let { try { context.unregisterReceiver(it) } catch (_: Exception) {} }
            tetherReceiver = null
            apReceiver?.let { try { context.unregisterReceiver(it) } catch (_: Exception) {} }
            apReceiver = null
            main.removeCallbacks(scanTick)
            hostedByScan = emptySet()
            tetheredWifi = emptySet()
            tetheredByCallback = emptySet()
            tetheredByBroadcast = emptySet()
            watching = false
        }
        refresh()
        updateDiscoveryLock()
    }

    private fun updateDiscoveryLock() {
        if (Looper.myLooper() != main.looper) {
            main.post { updateDiscoveryLock() }
            return
        }
        // The agent serves the LAN while Covey is on screen or a terminal is active; without
        // this lock Android's Wi-Fi drops the multicast mDNS queries of paired devices, so
        // they could not find a new address or port until Covey came to the front.
        val discover = (visible || terminalActive) && (directSig.isNotEmpty() ||
            (signature.isNotEmpty() && signature != "app-loopback"))
        if (discover && !lock.isHeld) lock.acquire()
        if (!discover && lock.isHeld) lock.release()
    }

    private fun emitState(state: String, payload: Map<String, Any?>) {
        currentState = state
        currentEndpoint = payload["endpoint"] as? String ?: ""
        @Suppress("UNCHECKED_CAST")
        currentSelected = payload["network"] as? Map<String, Any?>
        event(payload)
    }

    private fun stopReceiver() {
        if (signature.isEmpty() && child == null) return
        signature = ""; generation++
        currentEndpoint = ""
        worker.execute {
            child?.let { p -> p.destroy(); if (!p.waitFor(3, TimeUnit.SECONDS)) p.destroyForcibly() }
            child = null
        }
        updateDiscoveryLock()
    }

    private fun matchPolicy(policy: JSONObject?, options: List<Map<String, Any?>>): Map<String, Any?>? {
        if (policy == null) return null
        return matchWifiPolicy(
            policyHandle = policy.optString("network_handle"),
            policyCidr = policy.optString("cidr"),
            policyInterface = policy.optString("interface"),
            options = options,
            activeHandle = cm.activeNetwork?.networkHandle?.toString(),
            policySsid = policy.optString("ssid"),
            policyKind = policy.optString("kind"),
        )
    }

    /** A choice saved before networks carried their name learns it while that exact network is up. */
    private fun rememberChosenSsid(policy: JSONObject?, selected: Map<String, Any?>?) {
        if (policy == null || selected == null || policy.optString("ssid").isNotBlank()) return
        if (policy.optString("kind") != "wifi" || policy.optBoolean("direct")) return
        val ssid = selected["ssid"] as? String ?: return
        if (selected["network_handle"] != policy.optString("network_handle") ||
            selected["cidr"] != policy.optString("cidr")) return
        prefs.edit().putString("policy", policy.put("ssid", ssid).toString()).apply()
    }

    /** The joined network a resumable download binds to: the agent's link when it has a handle. */
    fun pullLan(): Map<String, Any?>? {
        val tetheredNow = tethered
        val options = networks().filter {
            !(it["network_handle"] as? String).isNullOrEmpty() && it["interface"] !in tetheredNow
        }
        val policy = prefs.getString("policy", null)?.let(::JSONObject)
        // A direct link hosted by the peer keeps this device on its station
        // interface, so it still owns a real Android network handle. Group-owner
        // interfaces have no handle and cannot be bound, so they stay excluded.
        if (policy != null && isDirectSubInterface(policy) && policy.optString("network_handle").isBlank()) return null
        return pickLanLink(matchPolicy(policy, options), options, emptySet(), cm.activeNetwork?.networkHandle?.toString())
    }

    private fun agentEnabled(): Boolean = DeviceSettings.prefs(context).getBoolean("agent_enabled", true)

    // A replaced APK can leave its native child alive. Recover the recorded main
    // Agent first, then scan /proc for any remaining own-UID main agent orphan. No root.
    private fun stopOrphanedMainAgent() {
        val state = File(context.filesDir, "covey")
        val record = File(state, "agent-status.json")
        val pid = try { JSONObject(record.readText()).optInt("pid", -1) } catch (_: Exception) { -1 }
        if (pid > 1 && pid != android.os.Process.myPid()) {
            val proc = File("/proc/$pid")
            val args = try { File(proc, "cmdline").readText().split('\u0000').filter { it.isNotEmpty() } } catch (_: Exception) { emptyList() }
            val index = args.indexOf("--state")
            val uid = try { File(proc, "status").readLines().firstOrNull { it.startsWith("Uid:") }?.trim()?.split(Regex("\\s+"))?.getOrNull(1)?.toIntOrNull() } catch (_: Exception) { null }
            if (index >= 0 && args.getOrNull(index + 1) == state.path &&
                isCoveyCoreBinaryName(File(args.firstOrNull() ?: "").name) &&
                uid == android.os.Process.myUid()
            ) {
                android.os.Process.sendSignal(pid, 15)
                fun gone(): Boolean = !File(proc, "cmdline").exists() ||
                    try { File(proc, "cmdline").length() == 0L && File(proc, "cmdline").readBytes().isEmpty() } catch (_: Exception) { true }
                val until = android.os.SystemClock.elapsedRealtime() + 2000
                while (android.os.SystemClock.elapsedRealtime() < until) {
                    if (gone()) break
                    Thread.sleep(25)
                }
                if (!gone()) {
                    // Escalate to SIGKILL if a previous agent got wedged during shutdown.
                    runCatching { android.os.Process.sendSignal(pid, 9) }
                    val killUntil = android.os.SystemClock.elapsedRealtime() + 1000
                    while (android.os.SystemClock.elapsedRealtime() < killUntil) {
                        if (gone()) break
                        Thread.sleep(25)
                    }
                    if (!gone()) error("Previous Covey agent is still stopping")
                }
            }
        }
        StaleAgents.stopOwnUid()
    }

    /**
     * An agent that exits on its own (a crash, a vendor task killer, an
     * interface that vanished) used to stay down until the next network change,
     * leaving the phone unreachable in the background. Start it again with a
     * growing delay; one that ran for a while restarts quickly.
     */
    private fun restartAfterExit(startedAt: Long) {
        val ran = android.os.SystemClock.elapsedRealtime() - startedAt
        if (ran > RESTART_MAX_MS) restartDelayMs = RESTART_MIN_MS
        val delay = restartDelayMs
        restartDelayMs = nextRestartDelay(restartDelayMs)
        val expected = generation
        main.postDelayed({ if (expected == generation && signature.isEmpty()) refresh() }, delay)
    }

    /** Runs the direct listener on a second hosted link unless a managed direct link holds it. */
    private fun serveSecondHostedLink(link: Map<String, Any?>?) {
        val mine = hostedDirectSig.isNotEmpty() && directSig == hostedDirectSig
        if (link == null) {
            if (mine) stopDirectListener()
            hostedDirectSig = ""
            return
        }
        val iface = link["interface"] as? String ?: return
        val cidr = link["cidr"] as? String ?: return
        val next = "$iface:$cidr:8731"
        if (directSig.isNotEmpty() && directSig != next && !mine) return
        hostedDirectSig = next
        startDirectListener(iface, cidr, 8731)
    }

    private fun refresh(tetheringChanged: Boolean = false) {
        if (!agentEnabled()) {
            cancelHideStop()
            stopReceiver(); stopDirectListener()
            worker.execute {
                try { stopOrphanedMainAgent() } catch (e: Exception) {
                    main.post { emitState("receiver_error", mapOf("state" to "receiver_error", "error" to "Agent is still stopping: ${e.message}")) }
                }
                main.post { emitState("disabled", mapOf("state" to "disabled")) }
            }
            currentState = "disabled"
            emitState("disabled", mapOf("state" to "disabled"))
            KeepAwake.lanAvailable(context, false)
            return
        }
        if (!initialized) {
            cancelHideStop()
            stopReceiver(); serveSecondHostedLink(null); KeepAwake.lanAvailable(context, false)
            return
        }
        if (!visible && !terminalActive) {
            val hasProcess = signature.isNotEmpty() || child != null
            if (shouldDelayAgentStop(agentEnabled = true, visible = false, terminalActive = false, hasActiveProcess = hasProcess)) {
                scheduleHideStop()
            } else {
                cancelHideStop()
                stopReceiver(); serveSecondHostedLink(null); KeepAwake.lanAvailable(context, false)
            }
            return
        }
        cancelHideStop()
        var policy = prefs.getString("policy", null)?.let { JSONObject(it) }
        val options = networks()
        var selected = matchPolicy(policy, options)
        if (selected == null && policy != null && isDirectSubInterface(policy)) {
            val prevStr = prefs.getString("prev_policy", null)
            if (!prevStr.isNullOrBlank()) {
                prefs.edit().putString("policy", prevStr).remove("prev_policy").apply()
                policy = JSONObject(prevStr)
                selected = matchPolicy(policy, options)
            } else {
                prefs.edit().remove("policy").apply()
                policy = null
            }
        }
        rememberChosenSsid(policy, selected)
        // Every link is usable: the chosen one, else the default Wi-Fi, else any
        // other joined network, else a link this phone hosts (hotspot, USB or
        // other tethering, as Android reports them). The direct listener serves
        // the next hosted link.
        selected = pickLanLink(selected, options, tethered, cm.activeNetwork?.networkHandle?.toString())
        KeepAwake.lanAvailable(context, selected != null)
        val hosted = hostedLinks(options, tethered).filterNot {
            it["interface"] == selected?.get("interface") && it["cidr"] == selected?.get("cidr")
        }
        serveSecondHostedLink(hosted.firstOrNull())
        val handle = selected?.get("network_handle") as? String ?: ""
        val selectedKind = selected?.get("kind") as? String ?: ""
        val iface = selected?.get("interface") as? String ?: "lo"
        val cidr = selected?.get("cidr") as? String ?: "127.0.0.1/8"
        val next = "$handle:$iface:$cidr:$selectedKind"
        if (next == signature) {
            if (tetheringChanged) {
                currentSelected = selected
                event(statusSnapshot())
            }
            return
        }
        val route = android.util.AtomicFile(File(context.filesDir, "covey/android-agent-route.json"))
        val selection = JSONObject().put("selection", next).put("interface", iface)
            .put("cidr", cidr).put("kind", selectedKind)
            .put("handle", processNetworkHandle(cm, handle).orEmpty())
            .put("gateway", selected?.get("gateway") as? String ?: "")
        try {
            val output = route.startWrite()
            try {
                output.write(selection.toString().toByteArray(Charsets.UTF_8))
                route.finishWrite(output)
            } catch (e: Exception) {
                route.failWrite(output)
                throw e
            }
        } catch (e: Exception) {
            emitState("receiver_error", mapOf("state" to "receiver_error", "error" to e.message, "network" to selected))
            return
        }
        val alreadyStarted = signature.isNotEmpty()
        signature = next
        CoreRuntime.networkChanged()
        updateDiscoveryLock()
        val state = if (selected == null) "loopback" else "recovering"
        emitState(state, mapOf("state" to state, "network" to selected))
        // One core owns the chat socket and running agents. Only its LAN listener
        // and outgoing network selection change when Android changes networks.
        if (alreadyStarted) return
        val owner = ++generation
        val launchStartedAt = android.os.SystemClock.elapsedRealtime()
        worker.execute {
            try {
                if (owner != generation) return@execute
                val binary = GoBinaryManager.resolve(context, "core")
                check(binary.canExecute()) { "Bundled LAN agent unavailable" }
                val args = listOf(binary.path, "agent", "--defer-migrations", "--termux-home-files",
                    "--state", File(context.filesDir, "covey").path, "--follow-android-network",
                    "--port", "0", "--loopback-port", "8731")
                val builder = ProcessBuilder(args).redirectErrorStream(false)
                builder.environment().putAll(documentsEnvironment())
                builder.environment()["COVEY_NATIVE_LIB_DIR"] = context.applicationInfo.nativeLibraryDir
                stopOrphanedMainAgent()
                val process = builder.start()
                child = process
                val startedAt = android.os.SystemClock.elapsedRealtime()
                Thread {
                    try {
                        process.inputStream.bufferedReader().forEachLine { line ->
                            val ready = runCatching { JSONObject(line) }.getOrNull() ?: return@forEachLine
                            main.post {
                                if (owner == generation && ready.optString("selection") == signature) {
                                    val network = currentSelected
                                    val st = when {
                                        network == null -> "loopback"
                                        ready.optBoolean("discovery") -> "active"
                                        else -> "receiver_error"
                                    }
                                    val endpoint = if (network == null) "127.0.0.1:8731" else ready.optString("endpoint")
                                    emitState(st, mapOf("state" to st, "error" to ready.optString("discovery_error"),
                                        "network" to network, "endpoint" to endpoint, "device_id" to ready.optString("id")))
                                }
                            }
                        }
                    } catch (_: Exception) { /* Stream closed during stopReceiver(). */ }
                }.start()
                Thread {
                    val error = try {
                        process.errorStream.bufferedReader().use { reader ->
                            val tail = StringBuilder()
                            reader.forEachLine {
                                agentLine(it, process)
                                tail.append(it.take(1024))
                                if (tail.length > 4096) tail.delete(0, tail.length - 4096)
                            }
                            tail.toString()
                        }
                    } catch (_: Exception) { "" }
                    val code = try { process.waitFor() } catch (_: Exception) { -1 }
                    dozingChanged?.invoke(false)
                    busyChanged?.invoke(false)
                    KeepAwake.relayAwake(false)
                    val stale = StaleAgents.portInUse(error)
                    val stopped = if (stale && staleRetries++ < 1) {
                        val own = StaleAgents.stopOwnUid()
                        if (own > 0) own else StaleAgents.stopWithRoot(context)
                    } else 0
                    main.post {
                        if (owner != generation) return@post
                        signature = ""
                        updateDiscoveryLock()
                        if (stopped > 0) refresh()
                        else if (stale) emitState("stale_agent", mapOf("state" to "stale_agent", "network" to currentSelected,
                            "error" to "An earlier Covey agent still uses port 8731. Restart the phone to stop it."))
                        else {
                            emitState("receiver_error", mapOf("state" to "receiver_error", "network" to currentSelected,
                                "error" to "Listener stopped ($code). ${error.takeLast(1024)}"))
                            restartAfterExit(startedAt)
                        }
                    }
                }.start()
            } catch (e: Exception) {
                main.post {
                    if (owner == generation) {
                        signature = ""
                        emitState("receiver_error", mapOf("state" to "receiver_error", "network" to currentSelected, "error" to e.message))
                        if ((visible || terminalActive) && agentEnabled()) {
                            restartAfterExit(launchStartedAt)
                        }
                    }
                }
            }
        }
    }

    companion object {
        const val RESTART_MIN_MS = 3_000L
        const val HOSTED_SCAN_MS = 15_000L
        const val RESTART_MAX_MS = 60_000L
        const val HIDE_STOP_DELAY_MS = 5_000L
        fun nextRestartDelay(current: Long): Long = (current * 2).coerceAtMost(RESTART_MAX_MS)

        /** The bundled core, an older install's name, or a hot-swapped core (`core_<gen>.bin`). */
        fun isCoveyCoreBinaryName(name: String): Boolean =
            name == "libcovey_core.so" || name == "libbridge_agent.so" || name.startsWith("agent_") ||
                (name.startsWith("core_") && name.endsWith(".bin"))
    }
}
