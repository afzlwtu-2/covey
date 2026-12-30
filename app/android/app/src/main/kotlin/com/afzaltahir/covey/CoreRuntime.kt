package com.afzaltahir.covey

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.wifi.WifiManager
import android.util.AtomicFile
import org.json.JSONObject
import java.io.File
import java.util.concurrent.Executors

/** Only a fixed, packaged executable; no shell and no privileged process. */
object CoreRuntime {
    /**
     * The core's private state directory, created (or repaired) as 0700 before anything writes
     * into it. The core refuses a directory others can enter, and Android's AtomicFile creates
     * missing parents as 0771, so a file written first (the battery snapshot) must not make it.
     */
    fun stateDir(context: Context): File {
        val dir = File(context.filesDir, "covey")
        dir.mkdirs()
        try {
            if (android.system.Os.stat(dir.path).st_mode and 0b111111 != 0) {
                android.system.Os.chmod(dir.path, 0b111000000)
            }
        } catch (_: Exception) {
        }
        return dir
    }

    @Volatile private var process: Process? = null
    @Volatile private var refreshPullLan: (() -> Unit)? = null
    /** Handle and CIDR of a direct group this device joined as a station. */
    @Volatile var directNetworkProvider: (() -> Pair<String, String>?)? = null
    private val operationLock = Any()
    private val readers = Executors.newCachedThreadPool()
    fun cancel() { process?.let(::cancelProcess) }
    fun refreshPullNetwork() { refreshPullLan?.invoke() }

    private fun cancelProcess(p: Process) {
        p.destroy()
        readers.submit {
            try {
                if (!p.waitFor(1200, java.util.concurrent.TimeUnit.MILLISECONDS)) {
                    p.destroyForcibly()
                }
            } catch (_: Exception) {
                p.destroyForcibly()
            }
        }
    }
    fun networkChanged() {
        // A running command keeps going: the core resumes transfers on another route.
        refreshPullNetwork()
    }

    /**
     * Starts a long-lived CLI process (such as remote desktop attach) bound to
     * the same network as one-shot commands: the selected Wi-Fi or
     * Direct link for LAN, and the app-visible Tailscale VPN when present.
     * The caller owns the process and its streams.
     */
    fun startStream(context: Context, arguments: List<String>): Process {
        val binary = GoBinaryManager.resolve(context, "core")
        check(binary.canExecute()) { "Bundled Go core is unavailable for this ABI" }
        val cm = context.getSystemService(ConnectivityManager::class.java)
        val cidrIndex = arguments.lastIndexOf("--lan-cidr")
        val cidr = if (cidrIndex >= 0 && cidrIndex + 1 < arguments.size) arguments[cidrIndex + 1] else null
        val transportIndex = arguments.lastIndexOf("--transport")
        val transportMode = if (transportIndex >= 0 && transportIndex + 1 < arguments.size) arguments[transportIndex + 1] else "lan"
        val selectedWifi = if (cidr != null && transportMode == "lan") {
            cm.allNetworks.firstOrNull { network ->
                val caps = cm.getNetworkCapabilities(network)
                caps != null && (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)) && !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) &&
                    cm.getLinkProperties(network)?.linkAddresses?.any { "${it.address.hostAddress}/${it.prefixLength}" == cidr } == true
            }
        } else null
        val directHandle = directNetworkProvider?.invoke()?.takeIf { cidr != null && it.second == cidr }?.first
        val builder = ProcessBuilder(listOf(binary.path) + arguments).redirectErrorStream(false)
        builder.environment()["TMPDIR"] = context.cacheDir.absolutePath
        processNetworkHandle(cm, selectedWifi?.networkHandle?.toString() ?: directHandle)?.let {
            builder.environment()["COVEY_NETWORK_HANDLE"] = it
        }
        val vpn = cm.activeNetwork?.takeIf {
            cm.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true
        }
        val tailnetIp = vpn?.let { cm.getLinkProperties(it) }?.linkAddresses
            ?.map { it.address }?.filterIsInstance<java.net.Inet4Address>()
            ?.firstOrNull { val b = it.address; b[0].toInt() == 100 && (b[1].toInt() and 0xff) in 64..127 }
        if (vpn != null && tailnetIp != null) {
            builder.environment()["COVEY_SYSTEM_TAILNET_HANDLE"] = vpn.networkHandle.toString()
            builder.environment()["COVEY_SYSTEM_TAILNET_IP"] = tailnetIp.hostAddress.orEmpty()
        }
        return builder.start()
    }

    fun execute(
        context: Context,
        arguments: List<String>,
        input: String,
        parallelProbe: Boolean = false,
        pullLan: (() -> Map<String, Any?>?)? = null,
        pullTailnet: (() -> Map<String, Any?>)? = null,
        onProgress: ((Map<String, Any?>) -> Unit)? = null
    ): String = if (parallelProbe) {
        run(context, arguments, input, false, onProgress = onProgress)
    } else synchronized(operationLock) {
        run(context, arguments, input, true, pullLan, pullTailnet, onProgress)
    }

    private fun run(
        context: Context,
        arguments: List<String>,
        input: String,
        track: Boolean,
        pullLan: (() -> Map<String, Any?>?)? = null,
        pullTailnet: (() -> Map<String, Any?>)? = null,
        onProgress: ((Map<String, Any?>) -> Unit)? = null
    ): String {
        val binary = GoBinaryManager.resolve(context, "core")
        check(binary.canExecute()) { "Bundled Go core is unavailable for this ABI" }
        if (GoBinaryManager.verboseEnabled(context)) {
            android.util.Log.d("Covey.Core", "cli exec ${binary.path} args=${arguments.joinToString(" ")}")
        }
        val wifi = context.getSystemService(WifiManager::class.java)
        val multicast = wifi.createMulticastLock("Covey discovery").apply { setReferenceCounted(false) }
        // Only while the core looks for peers, not for the whole (possibly hour-long) command.
        val discovery = MulticastWindow({ multicast.acquire() }, { if (multicast.isHeld) multicast.release() })
        val cm = context.getSystemService(ConnectivityManager::class.java)
        val cidrIndex = arguments.lastIndexOf("--lan-cidr")
        val cidr = if (cidrIndex >= 0 && cidrIndex + 1 < arguments.size) arguments[cidrIndex + 1] else null
        val transportIndex = arguments.lastIndexOf("--transport")
        val transportMode = if (transportIndex >= 0 && transportIndex + 1 < arguments.size) arguments[transportIndex + 1] else "lan"
        val selectedWifi = if (cidr != null && transportMode == "lan") {
            cm.allNetworks.firstOrNull { network ->
                val caps = cm.getNetworkCapabilities(network)
                caps != null && (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)) && !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) &&
                    cm.getLinkProperties(network)?.linkAddresses?.any { "${it.address.hostAddress}/${it.prefixLength}" == cidr } == true
            }
        } else null
        // A joined group is owned by this app's requestNetwork callback, so bind
        // it explicitly instead of relying on allNetworks enumeration order.
        val directHandle = directNetworkProvider?.invoke()?.takeIf { cidr != null && it.second == cidr }?.first
        val boundHandle = selectedWifi?.networkHandle?.toString() ?: directHandle
        if (track && GoBinaryManager.verboseEnabled(context)) {
            android.util.Log.d("Covey.Core", "network cidr=$cidr transport=$transportMode handle=$boundHandle")
        }
        val snapshot = if (pullLan != null) {
            AtomicFile(File.createTempFile("covey-pull-", ".json", context.cacheDir))
        } else null
        val manualLan = arguments.contains("--manual-lan-context")
        val snapshotLock = Any()
        var snapshotClosed = false
        var lastSnapshot: Map<String, Any?>? = null
        val publishSnapshot: () -> Unit = {
            if (snapshot != null) synchronized(snapshotLock) {
                if (!snapshotClosed) {
                    val lan = if (manualLan) emptyMap() else pullLan?.invoke().orEmpty()
                    val network = lan + pullTailnet?.invoke().orEmpty()
                    if (network != lastSnapshot) {
                        val file = snapshot.startWrite()
                        try {
                            file.write(JSONObject(network).toString().toByteArray())
                            snapshot.finishWrite(file)
                            lastSnapshot = network
                        } catch (e: Exception) {
                            snapshot.failWrite(file)
                            throw e
                        }
                    }
                }
            }
        }
        fun refreshSnapshot() {
            try { publishSnapshot() } catch (e: Exception) {
                android.util.Log.w("Covey.Core", "Cannot update the download network", e)
            }
        }
        var child: Process? = null
        val running = java.util.concurrent.atomic.AtomicReference<Process>()
        val callback = object : ConnectivityManager.NetworkCallback() {
            // A new or changed Wi-Fi link makes the core search again, so reopen the window.
            override fun onAvailable(network: Network) { discovery.open(); refreshSnapshot() }
            override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) { refreshSnapshot() }
            // A lost or changed link does not stop the command: the core resumes
            // transfers on another route, and other commands fail on their own.
            override fun onLost(network: Network) { refreshSnapshot() }
            override fun onLinkPropertiesChanged(network: Network, link: LinkProperties) { discovery.open(); refreshSnapshot() }
        }
        val defaultCallback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) { refreshSnapshot() }
            override fun onLost(network: Network) { refreshSnapshot() }
            override fun onLinkPropertiesChanged(network: Network, link: LinkProperties) { refreshSnapshot() }
            override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) { refreshSnapshot() }
        }
        var watching = false
        var watchingDefault = false
        try {
            if (snapshot != null || boundHandle != null) {
                discovery.open()
                cm.registerNetworkCallback(NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI).addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET).build(), callback)
                watching = true
            }
            val policyArgs = if (snapshot != null) listOf("--require-pull-network-policy") else emptyList()
            val execFile = if (binary.exists()) binary else GoBinaryManager.resolve(context, "core")
            val builder = ProcessBuilder(listOf(execFile.path) + policyArgs + arguments).redirectErrorStream(false)
            // Runs as this app's UID; no Termux, root or shared admin state.
            builder.environment()["TMPDIR"] = context.cacheDir.absolutePath
            val interfaceIndex = arguments.lastIndexOf("--interface")
            if (cidr != null && interfaceIndex >= 0 && interfaceIndex + 1 < arguments.size) {
                builder.environment()["COVEY_SYNC_INTERFACE"] = arguments[interfaceIndex + 1]
                builder.environment()["COVEY_SYNC_CIDR"] = cidr
            }
            if (snapshot != null) {
                publishSnapshot()
                refreshPullLan = ::refreshSnapshot
                cm.registerDefaultNetworkCallback(defaultCallback)
                watchingDefault = true
                builder.environment()["COVEY_PULL_LAN"] = snapshot.baseFile.path
            }
            processNetworkHandle(cm, boundHandle)?.let {
                builder.environment()["COVEY_NETWORK_HANDLE"] = it
            }
            // Use the VPN visible to this app. An excluded app has a physical
            // default network and continues to use the app-private node.
            val defaultNetwork = cm.activeNetwork
            val vpn = defaultNetwork?.takeIf {
                cm.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true
            }
            val tailnetIp = vpn?.let { cm.getLinkProperties(it) }?.linkAddresses
                ?.map { it.address }?.filterIsInstance<java.net.Inet4Address>()
                ?.firstOrNull {
                    val bytes = it.address
                    bytes[0].toInt() == 100 && (bytes[1].toInt() and 0xff) in 64..127
                }
            if (vpn != null && tailnetIp != null) {
                builder.environment()["COVEY_SYSTEM_TAILNET_HANDLE"] = vpn.networkHandle.toString()
                builder.environment()["COVEY_SYSTEM_TAILNET_IP"] = tailnetIp.hostAddress.orEmpty()
            }
            val started = builder.start()
            child = started
            running.set(started)
            if (track) process = started
            val stdout = readers.submit<String> { started.inputStream.bufferedReader().use { it.readText() } }
            val stderr = readers.submit<String> {
                val tail = StringBuilder()
                try {
                    started.errorStream.bufferedReader().use { reader ->
                        reader.forEachLine { line ->
                            if (onProgress != null && line.startsWith("{")) {
                                try {
                                    val obj = JSONObject(line)
                                    if (obj.has("transfer_state")) {
                                        onProgress(mapOf(
                                            "transfer_state" to obj.optString("transfer_state"),
                                            "transport" to obj.optString("transport"),
                                            "endpoint" to obj.optString("endpoint"),
                                        ))
                                        return@forEachLine
                                    }
                                    obj.optJSONObject("download")?.let {
                                        onProgress(mapOf("download" to mapOf(
                                            "name" to it.optString("name"),
                                            "done" to it.optLong("done"),
                                            "total" to it.optLong("total"),
                                        )))
                                        return@forEachLine
                                    }
                                    if (obj.has("sent_bytes")) {
                                        onProgress(mapOf(
                                            "sent_bytes" to obj.optLong("sent_bytes"),
                                            "total_bytes" to obj.optLong("total_bytes"),
                                            "method" to "send-file",
                                        ))
                                        return@forEachLine
                                    }
                                    if (obj.has("verified_bytes")) {
                                        onProgress(mapOf(
                                            "file" to obj.optString("file"),
                                            "verified_bytes" to obj.optLong("verified_bytes"),
                                            "total_bytes" to obj.optLong("total_bytes"),
                                            "mib_per_second" to obj.optDouble("mib_per_second", 0.0),
                                            "elapsed_ms" to obj.optLong("elapsed_ms", 0L),
                                            "method" to obj.optString("method"),
                                            "transport" to obj.optString("transport"),
                                        ) + if (obj.has("copied_bytes")) mapOf("copied_bytes" to obj.optLong("copied_bytes")) else emptyMap())
                                        return@forEachLine
                                    }
                                    if (obj.optBoolean("route_switched", false)) {
                                        onProgress(mapOf(
                                            "route_switched" to true,
                                            "from" to obj.optString("from"),
                                            "to" to obj.optString("to"),
                                            "endpoint" to obj.optString("endpoint"),
                                        ))
                                        return@forEachLine
                                    }
                                    if (obj.optBoolean("ssh_output", false)) {
                                        onProgress(mapOf(
                                            "ssh_output" to true,
                                            "stream" to obj.optString("stream"),
                                            "chunk" to obj.optString("chunk"),
                                        ))
                                        return@forEachLine
                                    }
                                } catch (_: Exception) { /* fall through to error tail */ }
                            }
                            if (tail.isNotEmpty()) tail.append('\n')
                            tail.append(line)
                            if (tail.length > 65536) tail.delete(0, tail.length - 65536)
                        }
                    }
                } catch (_: Exception) { /* stream closed during cancel() */ }
                tail.toString()
            }
            started.outputStream.bufferedWriter().use { it.write(input) }
            val code = started.waitFor()
            val out = stdout.get()
            val err = stderr.get()
            check(code == 0) { err.ifBlank { "Core exited with $code" } }
            return out
        } finally {
            running.set(null)
            child?.destroy()
            if (track) {
                refreshPullLan = null
                process = null
            }
            if (watching) cm.unregisterNetworkCallback(callback)
            if (watchingDefault) cm.unregisterNetworkCallback(defaultCallback)
            if (snapshot != null) synchronized(snapshotLock) {
                snapshotClosed = true
                snapshot.delete()
            }
            discovery.close()
        }
    }
}
