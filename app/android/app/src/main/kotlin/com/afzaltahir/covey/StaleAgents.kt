package com.afzaltahir.covey

import android.content.Context
import java.io.File
import java.util.concurrent.TimeUnit

/**
 * Agents of an updated or uninstalled Covey install can survive an app stop
 * or uninstall on some devices and keep the agent port. Orphans under our own
 * app UID are stopped directly without Root; orphans under another uninstalled
 * UID require Root (Standard and Shizuku explain that a restart clears them).
 */
internal object StaleAgents {
    // Covey installs as com.termux; older installs used com.afzaltahir.covey.
    private val owners = listOf("/com.termux-", "/com.afzaltahir.covey-")

    fun portInUse(error: String): Boolean =
        error.contains("address already in use", ignoreCase = true)

    /** Matches an orphaned Covey main agent command line (excludes direct-link helpers). */
    fun isOwnMainAgentArgs(args: List<String>): Boolean {
        val bin = File(args.firstOrNull() ?: return false).name
        if (!LanCoordinator.isCoveyCoreBinaryName(bin)) return false
        if (args.getOrNull(1) != "agent") return false
        return args.contains("--follow-android-network") || args.contains("--loopback-port")
    }

    /**
     * Stops orphaned Covey main agents running under this app's own UID without Root
     * (for example after an in-place APK update when agent-status.json was stale or missing).
     * Returns how many were stopped.
     */
    fun stopOwnUid(): Int {
        val myPid = android.os.Process.myPid()
        val myUid = android.os.Process.myUid()
        val procs = File("/proc").listFiles() ?: return 0
        val targets = mutableListOf<Int>()
        for (dir in procs) {
            val pid = dir.name.toIntOrNull() ?: continue
            if (pid <= 1 || pid == myPid) continue
            val args = runCatching {
                File(dir, "cmdline").readText().split('\u0000').filter { it.isNotEmpty() }
            }.getOrNull() ?: continue
            if (!isOwnMainAgentArgs(args)) continue
            val uid = runCatching {
                File(dir, "status").readLines().firstOrNull { it.startsWith("Uid:") }
                    ?.trim()?.split(Regex("\\s+"))?.getOrNull(1)?.toIntOrNull()
            }.getOrNull()
            if (uid != myUid) continue
            targets.add(pid)
        }
        if (targets.isEmpty()) return 0
        for (pid in targets) {
            runCatching { android.os.Process.sendSignal(pid, 15) }
        }
        fun alive(pid: Int): Boolean {
            val f = File("/proc/$pid/cmdline")
            if (!f.exists()) return false
            return runCatching { f.readBytes().isNotEmpty() }.getOrDefault(false)
        }
        val until = android.os.SystemClock.elapsedRealtime() + 2000
        while (android.os.SystemClock.elapsedRealtime() < until && targets.any(::alive)) {
            Thread.sleep(25)
        }
        val stillAlive = targets.filter(::alive)
        if (stillAlive.isNotEmpty()) {
            for (pid in stillAlive) {
                runCatching { android.os.Process.sendSignal(pid, 9) }
            }
            val killUntil = android.os.SystemClock.elapsedRealtime() + 1000
            while (android.os.SystemClock.elapsedRealtime() < killUntil && stillAlive.any(::alive)) {
                Thread.sleep(25)
            }
        }
        return targets.count { !alive(it) }
    }

    /** Stops stale agents with Root. Returns how many were stopped. */
    fun stopWithRoot(context: Context): Int {
        val prefs = DeviceSettings.prefs(context)
        if (!prefs.getBoolean("root_enabled", false)) return 0
        val myUid = android.os.Process.myUid()
        // Only our own bundled binaries (libcovey_*) from a Covey package, running
        // under a different UID, are matched.
        val pattern = owners.joinToString("|") { "*${it}*/libcovey_*" }
        val script = """
            for d in /proc/[0-9]*; do
              exe=${'$'}(readlink ${'$'}d/exe 2>/dev/null) || continue
              case "${'$'}exe" in $pattern) ;; *) continue ;; esac
              uid=${'$'}(stat -c %u ${'$'}d 2>/dev/null)
              [ "${'$'}uid" = "$myUid" ] && continue
              kill ${'$'}{d#/proc/} 2>/dev/null && echo ${'$'}{d#/proc/}
            done
        """.trimIndent()
        return runCatching {
            val child = ProcessBuilder("su", "-c", script).redirectErrorStream(true).start()
            val out = child.inputStream.bufferedReader().use { it.readText() }
            if (!child.waitFor(10, TimeUnit.SECONDS)) {
                child.destroyForcibly()
                return 0
            }
            out.lines().count { it.trim().toIntOrNull() != null }
        }.getOrDefault(0)
    }
}
