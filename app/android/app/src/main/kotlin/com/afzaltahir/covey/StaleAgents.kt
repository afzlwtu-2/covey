package com.afzaltahir.covey

import android.content.Context
import java.util.concurrent.TimeUnit

/**
 * Agents of an uninstalled DeviceBridge or earlier Covey install can survive
 * the uninstall on some devices and keep the agent port. They run under
 * another app UID, so only Root can stop them; Standard and Shizuku explain
 * that a restart clears them.
 */
internal object StaleAgents {
    private val owners = listOf("/dev.devicebridge.devicebridge-", "/com.afzaltahir.covey-")

    fun portInUse(error: String): Boolean =
        error.contains("address already in use", ignoreCase = true)

    /** Stops stale agents with Root. Returns how many were stopped. */
    fun stopWithRoot(context: Context): Int {
        val prefs = context.getSharedPreferences("devicebridge-settings", Context.MODE_PRIVATE)
        if (!prefs.getBoolean("root_enabled", false)) return 0
        val myUid = android.os.Process.myUid()
        // Only our own bundled binaries (libcovey_*, or libbridge_* before the
        // rename) from a DeviceBridge or Covey package, running under a
        // different UID, are matched.
        val pattern = owners.joinToString("|") { "*${it}*/libcovey_*|*${it}*/libbridge_*" }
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
