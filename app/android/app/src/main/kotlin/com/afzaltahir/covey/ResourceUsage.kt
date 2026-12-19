package com.afzaltahir.covey

import android.os.Process
import android.os.SystemClock
import android.system.Os
import android.system.OsConstants
import org.json.JSONObject
import java.io.File
import java.io.InputStream
import java.net.InetAddress
import java.util.concurrent.TimeUnit

/** Samples only this Android UID, when the visible Home screen requests status. */
internal class ResourceUsage {
    private data class ProcessSample(
        val name: String,
        val start: Long,
        val cpuMs: Double,
        val state: Char = 'S',
    )

    companion object {
        private val coveyExes = setOf(
            "libcovey_core.so",
            "libcovey_tailnet.so",
            "libcovey_wg.so",
            "libcovey_sync.so",
            "sshd",
        )

        /** True when a same-UID process is a user/background Termux workspace process. */
        internal fun isWorkspaceProcess(
            name: String,
            exe: String,
            cwd: String,
            cmdline: String,
            envHasChatId: Boolean,
            state: Char,
            termuxRoots: List<String>,
        ): Boolean {
            if (state == 'Z' || envHasChatId) return false
            val exeBase = exe.substringAfterLast('/')
            if (exeBase in coveyExes || name in coveyExes) return false
            if (name.startsWith("libcovey_") || name.startsWith("agent_")) return false
            if ((name == "adb" || exeBase == "adb") && cmdline.contains("fork-server")) {
                return false
            }
            return termuxRoots.any { root ->
                exe == root || exe.startsWith("$root/") ||
                    cwd == root || cwd.startsWith("$root/")
            }
        }
    }

    private val uid = Process.myUid()
    private val pid = Process.myPid()
    private val ticksPerSecond = runCatching { Os.sysconf(OsConstants._SC_CLK_TCK) }.getOrDefault(0L)
    private var previous = emptyMap<Int, ProcessSample>()
    private var previousMs = 0L
    private var previousUiCpuMs = 0L
    private var batterySampleMs = -60_000L
    private var batterySample = emptyMap<String, Any>()
    private var proxySampleMs = -6_000L
    private var proxySampleKey: Pair<Int, Set<Int>>? = null
    private var proxySample: Set<Int>? = null

    fun trafficConnections(filesDir: File, rootDiagnostics: Boolean): Map<String, Any?> {
        val children = readProcesses()
        val sockets = mutableMapOf<Int, MutableList<Map<String, Any?>>>()
        val pidPattern = Regex("""\bpid=(\d+)""")
        val uidPattern = Regex("""\buid:(\d+)""")
        val received = Regex("""\bbytes_received:(\d+)""")
        val sent = Regex("""\bbytes_sent:(\d+)""")
        val acked = Regex("""\bbytes_acked:(\d+)""")
        val args = listOf("ss", "-H", "-tunaipe")
        val collect: (InputStream) -> Boolean = { input ->
            var owners = emptySet<Int>()
            var proto = ""
            var peer = ""
            var rx: Long? = null
            var tx: Long? = null
            var visible = false
            fun flush() {
                if (peer.isNotEmpty() && !peer.endsWith(":*")) {
                    for (owner in owners) {
                        val list = sockets.getOrPut(owner) { mutableListOf() }
                        if (list.size < 64) {
                            list.add(
                                mapOf(
                                    "proto" to proto,
                                    "peer" to peer,
                                    "bytes_received" to rx,
                                    "bytes_sent" to tx,
                                ),
                            )
                        }
                    }
                }
                rx = null
                tx = null
            }
            input.bufferedReader().lineSequence().forEach { line ->
                val text = line.trim()
                if (text.startsWith("tcp ") || text.startsWith("udp ")) {
                    flush()
                    val socketUid = uidPattern.find(text)?.groupValues?.get(1)?.toIntOrNull()
                    owners = if (socketUid == null || socketUid == uid) {
                        pidPattern.findAll(text).mapNotNull { it.groupValues[1].toIntOrNull() }
                            .filter { owner ->
                                (owner == pid || owner in children) &&
                                    runCatching { Os.stat("/proc/$owner").st_uid == uid }.getOrDefault(false)
                            }.toSet()
                    } else emptySet()
                    val parts = text.split(Regex("\\s+"), limit = 7)
                    proto = parts.getOrNull(0).orEmpty()
                    peer = parts.getOrNull(5).orEmpty()
                    visible = visible || owners.isNotEmpty()
                }
                if (owners.isNotEmpty()) {
                    received.find(text)?.groupValues?.get(1)?.toLongOrNull()?.let { rx = it }
                    sent.find(text)?.groupValues?.get(1)?.toLongOrNull()?.let { tx = it }
                    if (tx == null) {
                        acked.find(text)?.groupValues?.get(1)?.toLongOrNull()?.let { tx = it }
                    }
                }
            }
            flush()
            visible
        }
        var visible = runProcessRead(args, collect) == true
        if (!visible && rootDiagnostics) {
            sockets.clear()
            visible = runRootRead("test \"\$(id -u)\" = 0 && ss -H -tunaipe", collect) == true
        }
        if (!visible) {
            if (readProcNetSockets(children, sockets)) {
                visible = true
            }
        }
        val extraProcessNames = mutableMapOf<Int, String>()
        val stateDir = File(filesDir, "covey")
        if (mergeGatewayFlows(stateDir, sockets, extraProcessNames)) {
            visible = true
        }
        val termuxPaths = listOf(TermuxPaths.prefix(filesDir), TermuxPaths.home(filesDir)).map { it.path + "/" }
        val allOwners = LinkedHashMap<Int, String>()
        for ((owner, sample) in children) allOwners[owner] = sample.name
        allOwners[pid] = "Covey"
        for ((owner, name) in extraProcessNames) {
            allOwners.putIfAbsent(owner, name)
        }
        val processes = allOwners.entries.sortedBy { it.key }.take(128).map { (owner, name) ->
            val exe = if (owner > 0) runCatching { Os.readlink("/proc/$owner/exe") }.getOrDefault("") else ""
            val cwd = if (owner > 0) runCatching { Os.readlink("/proc/$owner/cwd") }.getOrDefault("") else ""
            val group = when {
                owner == pid || name.startsWith("libcovey_core") || name.startsWith("libcovey_tailne") ||
                    name.startsWith("libcovey_wg") || name.startsWith("agent_") ||
                    exe.substringAfterLast('/') == "libcovey_core.so" -> "app"
                owner < 0 || termuxPaths.any { exe.startsWith(it) || cwd.startsWith(it) } -> "termux"
                else -> "bundled"
            }
            mapOf("pid" to owner, "name" to name, "group" to group, "connections" to sockets[owner].orEmpty())
        }
        return mapOf("processes" to processes, "socket_access" to visible)
    }

    /** Non-root fallback: maps this UID's /proc/net/{tcp,tcp6,udp,udp6} inodes via /proc/<pid>/fd. */
    private fun readProcNetSockets(
        children: Map<Int, ProcessSample>,
        sockets: MutableMap<Int, MutableList<Map<String, Any?>>>,
    ): Boolean {
        val inodeToOwner = mutableMapOf<String, Int>()
        val candidatePids = children.keys + pid
        for (p in candidatePids) {
            val fds = runCatching { File("/proc/$p/fd").listFiles() }.getOrNull() ?: continue
            for (fd in fds) {
                val target = runCatching { Os.readlink(fd.path) }.getOrNull() ?: continue
                if (target.startsWith("socket:[") && target.endsWith("]")) {
                    val inode = target.substring(8, target.length - 1)
                    inodeToOwner[inode] = p
                }
            }
        }
        if (inodeToOwner.isEmpty()) return false
        var any = false
        val tables = listOf(
            "tcp" to "/proc/net/tcp",
            "tcp" to "/proc/net/tcp6",
            "udp" to "/proc/net/udp",
            "udp" to "/proc/net/udp6",
        )
        for ((proto, path) in tables) {
            val lines = runCatching { File(path).readLines() }.getOrNull() ?: continue
            for (line in lines.drop(1)) {
                val fields = line.trim().split(Regex("\\s+"))
                if (fields.size < 10) continue
                if (fields[7].toIntOrNull() != uid) continue
                val inode = fields[9]
                val owner = inodeToOwner[inode] ?: continue
                val peer = decodeProcAddr(fields[2]) ?: continue
                if (peer.endsWith(":0") || peer.startsWith("0.0.0.0:") || peer.startsWith("[::]:")) continue
                val list = sockets.getOrPut(owner) { mutableListOf() }
                if (list.size < 64) {
                    list.add(
                        mapOf(
                            "proto" to proto,
                            "peer" to peer,
                            "bytes_received" to null,
                            "bytes_sent" to null,
                        ),
                    )
                    any = true
                }
            }
        }
        return any
    }

    private fun decodeProcAddr(hexAddrPort: String): String? {
        val parts = hexAddrPort.split(':')
        if (parts.size != 2) return null
        val port = parts[1].toIntOrNull(16) ?: return null
        val hex = parts[0]
        return when (hex.length) {
            8 -> {
                val b = ByteArray(4) { i -> hex.substring((3 - i) * 2, (4 - i) * 2).toInt(16).toByte() }
                val ip = runCatching { InetAddress.getByAddress(b).hostAddress }.getOrNull() ?: return null
                "$ip:$port"
            }
            32 -> {
                val b = ByteArray(16)
                for (w in 0 until 4) {
                    val word = hex.substring(w * 8, (w + 1) * 8)
                    for (i in 0 until 4) {
                        b[w * 4 + i] = word.substring((3 - i) * 2, (4 - i) * 2).toInt(16).toByte()
                    }
                }
                val ip = runCatching { InetAddress.getByAddress(b).hostAddress }.getOrNull() ?: return null
                "[$ip]:$port"
            }
            else -> null
        }
    }

    /** Merges active/recent flows recorded by Covey VPN (network-vpn-status.json) and process proxy. */
    private fun mergeGatewayFlows(
        stateDir: File,
        sockets: MutableMap<Int, MutableList<Map<String, Any?>>>,
        extraProcessNames: MutableMap<Int, String>,
    ): Boolean {
        val cutoff = System.currentTimeMillis() - 30_000L
        var mergedAny = false
        for (name in listOf("network-vpn-status.json", "network-proxy-flows.json")) {
            val file = File(stateDir, name)
            if (!file.isFile) continue
            val doc = runCatching { JSONObject(file.readText()) }.getOrNull() ?: continue
            val pubPid = doc.optInt("pid", 0)
            if (pubPid > 0 && !File("/proc/$pubPid").exists()) continue
            val flows = doc.optJSONArray("flows") ?: continue
            for (i in 0 until flows.length()) {
                val f = flows.optJSONObject(i) ?: continue
                val active = f.optBoolean("active", false)
                val lastSeen = f.optLong("last_seen_ms", 0L)
                if (!active && lastSeen < cutoff) continue
                val source = f.optString("source", if (name.contains("vpn")) "vpn" else "proxy")
                val flowPid = f.optInt("pid", 0)
                val owner = if (flowPid > 0) flowPid else if (source == "vpn") -1 else -2
                val procName = f.optString("process", "").ifEmpty {
                    if (flowPid > 0) flowPid.toString()
                    else if (source == "vpn") "Covey VPN gateway"
                    else "Covey process proxy"
                }
                extraProcessNames.putIfAbsent(owner, procName)
                val list = sockets.getOrPut(owner) { mutableListOf() }
                if (list.size < 64) {
                    list.add(
                        mapOf(
                            "proto" to f.optString("proto", "tcp"),
                            "peer" to f.optString("peer", ""),
                            "bytes_received" to f.optLong("bytes_received", 0L),
                            "bytes_sent" to f.optLong("bytes_sent", 0L),
                            "source" to source,
                            "blocked" to f.optBoolean("blocked", false),
                        ),
                    )
                    mergedAny = true
                }
            }
        }
        return mergedAny
    }

    @Synchronized
    fun sample(): Map<String, Any?> {
        val now = SystemClock.uptimeMillis()
        val uiCpuMs = Process.getElapsedCpuTime()
        val elapsed = now - previousMs
        val current = if (ticksPerSecond > 0) readProcesses() else emptyMap()
        val comparable = previousMs != 0L && elapsed in 1..12_000
        val processes = if (comparable) current.mapNotNull { (childPid, process) ->
            val old = previous[childPid]?.takeIf { it.start == process.start } ?: return@mapNotNull null
            val delta = process.cpuMs - old.cpuMs
            if (delta < 0) return@mapNotNull null
            Pair(process.name, 100 * delta / elapsed)
        } else emptyList()
        val appCpu = if (comparable && uiCpuMs >= previousUiCpuMs) {
            100.0 * (uiCpuMs - previousUiCpuMs) / elapsed
        } else null
        previous = current
        previousMs = now
        previousUiCpuMs = uiCpuMs
        return mapOf(
            "app_cpu_percent" to appCpu,
            "child_cpu_percent" to processes.takeIf { it.isNotEmpty() }?.sumOf { it.second },
            "visible_processes" to current.size,
            "processes" to processes.sortedByDescending { it.second }.take(8)
                .map { (name, cpu) -> mapOf("name" to name, "cpu_percent" to cpu) }
        )
    }

    /** Lists detached/background Termux processes running under this app's UID (no root needed). */
    fun workspaceProcesses(filesDir: File): Map<String, Any> {
        val roots = linkedSetOf(
            TermuxPaths.prefix(filesDir).path,
            TermuxPaths.home(filesDir).path,
            "/data/data/com.termux/files/usr",
            "/data/data/com.termux/files/home",
            "/data/user/0/com.termux/files/usr",
            "/data/user/0/com.termux/files/home",
        ).toList()
        val names = mutableListOf<String>()
        for ((childPid, sample) in readProcesses().entries.sortedBy { it.key }) {
            if (sample.state == 'Z' || sample.name.startsWith("libcovey_") || sample.name.startsWith("agent_")) {
                continue
            }
            val exe = runCatching { Os.readlink("/proc/$childPid/exe") }.getOrDefault("")
            val cwd = runCatching { Os.readlink("/proc/$childPid/cwd") }.getOrDefault("")
            val cmdline = runCatching {
                File("/proc/$childPid/cmdline").readBytes()
                    .toString(Charsets.UTF_8)
                    .replace('\u0000', ' ')
            }.getOrDefault("")
            val hasChatId = runCatching {
                File("/proc/$childPid/environ").readBytes()
                    .toString(Charsets.ISO_8859_1)
                    .split('\u0000')
                    .any { it.startsWith("COVEY_CHAT_ID=") && it.length > "COVEY_CHAT_ID=".length }
            }.getOrDefault(false)
            if (isWorkspaceProcess(sample.name, exe, cwd, cmdline, hasChatId, sample.state, roots)) {
                val label = exe.substringAfterLast('/').ifEmpty { sample.name }
                names.add(label)
            }
        }
        val tmuxRunning = TerminalService.keepingWorkspace
        return mapOf(
            "running" to (names.isNotEmpty() || tmuxRunning),
            "background_count" to names.size,
            "processes" to names.take(6),
            "tmux_running" to tmuxRunning,
        )
    }

    private fun readProcesses(): Map<Int, ProcessSample> {
        val result = mutableMapOf<Int, ProcessSample>()
        for (entry in File("/proc").list().orEmpty()) {
            val childPid = entry.toIntOrNull() ?: continue
            if (childPid == pid) continue
            try {
                if (Os.stat("/proc/$entry").st_uid != uid) continue
                val stat = File("/proc/$entry/stat").readText()
                val start = stat.indexOf('(')
                val end = stat.lastIndexOf(')')
                if (start < 0 || end <= start) continue
                val fields = stat.substring(end + 1).trim().split(' ')
                val state = fields.getOrNull(0)?.firstOrNull() ?: 'S'
                val user = fields.getOrNull(11)?.toLongOrNull() ?: continue
                val kernel = fields.getOrNull(12)?.toLongOrNull() ?: continue
                val started = fields.getOrNull(19)?.toLongOrNull() ?: continue
                val name = stat.substring(start + 1, end).filterNot { it.isISOControl() }
                result[childPid] = ProcessSample(name, started, (user + kernel) * 1000.0 / ticksPerSecond, state)
            } catch (_: Exception) {
                // A process may exit or be hidden by Android before the read.
            }
        }
        return result
    }

    @Synchronized
    fun batteryDiagnostics(packageName: String, enabled: Boolean): Map<String, Any> {
        if (!enabled) {
            batterySample = emptyMap()
            batterySampleMs = -60_000L
            return batterySample
        }
        val now = SystemClock.elapsedRealtime()
        if (now - batterySampleMs < 60_000L) return batterySample
        batterySampleMs = now
        val cmd = "dumpsys -t 2 batterystats -c '$packageName'"
        batterySample = runRootRead(cmd) { input ->
            val stats = mutableMapOf<String, Any>()
            var alarmCount = 0L
            var verifiedReport = false
            input.bufferedReader().forEachLine { line ->
                val fields = line.split(',')
                if (fields.getOrNull(0)?.toIntOrNull() == null) return@forEachLine
                if (fields.getOrNull(3) == "vers") verifiedReport = true
                if (fields.getOrNull(1)?.toIntOrNull() != uid || fields.getOrNull(2) != "l") return@forEachLine
                when (fields.getOrNull(3)) {
                    "wua" -> fields.lastOrNull()?.toLongOrNull()?.let { alarmCount += it }
                    "awl" -> fields.getOrNull(4)?.toLongOrNull()?.let { stats["partial_wake_lock_ms"] = it }
                    "pwi" -> if (fields.getOrNull(4) == "uid") {
                        fields.getOrNull(5)?.toDoubleOrNull()?.takeIf { it.isFinite() && it >= 0 }
                            ?.let { stats["estimated_mah"] = it }
                    }
                }
            }
            if (verifiedReport) stats["wakeup_alarms"] = alarmCount
            stats.toMap()
        } ?: emptyMap()
        return batterySample
    }

    /** Resolve TCP client UIDs from the outgoing loopback socket, when visible. */
    @Synchronized
    fun proxyClientUids(serverPort: Int, clientPorts: Set<Int>): Set<Int>? {
        if (serverPort !in 1024..65535 || clientPorts.isEmpty()) return emptySet()
        val now = SystemClock.elapsedRealtime()
        val key = serverPort to clientPorts
        if (now - proxySampleMs < 6_000L) {
            return proxySample.takeIf { proxySampleKey == key }
        }
        proxySampleMs = now
        proxySampleKey = key
        proxySample = runRootRead("cat /proc/net/tcp") { input ->
            val uids = mutableSetOf<Int>()
            val remote = "0100007F:%04X".format(serverPort)
            input.bufferedReader().forEachLine { line ->
                val fields = line.trim().split(Regex("\\s+"), limit = 9)
                if (fields.size < 8 || fields[2] != remote || fields[3] != "01") return@forEachLine
                val source = fields[1]
                if (!source.startsWith("0100007F:")) return@forEachLine
                val port = source.substringAfter(':').toIntOrNull(16)
                if (port in clientPorts) fields[7].toIntOrNull()?.let(uids::add)
            }
            uids.toSet()
        }
        return proxySample
    }

    private fun <T> runRootRead(command: String, read: (InputStream) -> T): T? {
        return runProcessRead(listOf("su", "-c", command), read)
    }

    private fun <T> runProcessRead(args: List<String>, read: (InputStream) -> T): T? {
        val process = runCatching { ProcessBuilder(args).redirectErrorStream(true).start() }
            .getOrNull() ?: return null
        val output = java.util.concurrent.FutureTask { process.inputStream.use(read) }
        val reader = Thread(output, "Covey diagnostics").apply { isDaemon = true; start() }
        return try {
            if (process.waitFor(3, TimeUnit.SECONDS) && process.exitValue() == 0) {
                output.get(250, TimeUnit.MILLISECONDS)
            } else null
        } catch (_: Exception) {
            null
        } finally {
            process.destroyForcibly()
            output.cancel(true)
            reader.interrupt()
        }
    }
}
