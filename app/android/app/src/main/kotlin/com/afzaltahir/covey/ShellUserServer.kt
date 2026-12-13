// Runs `shudo` commands from Covey's own Termux as Android's shell user, through Covey's Shizuku grant, root or Local ADB, over a private Unix socket.
package com.afzaltahir.covey

import android.content.Context
import android.content.pm.PackageManager
import android.net.LocalServerSocket
import android.net.LocalSocket
import android.net.LocalSocketAddress
import android.os.Process as AndroidProcess
import android.util.Log
import org.json.JSONObject
import rikka.shizuku.Shizuku
import java.io.BufferedInputStream
import java.io.DataInputStream
import java.io.File
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread

/**
 * Listens on STATE/shell-user.sock (mode 0600). Only connections from this app's UID are
 * served, which means Covey's own Termux, since it runs as the same app. Paired devices
 * that already have "Terminal and commands" on this phone reach it through that terminal,
 * exactly as they could through Shizuku's rish.
 *
 * Frames: a type byte, a big-endian uint32 length, then the payload (see
 * cmd/covey-core/shell_user.go). Shizuku runs the command with its own identity: the shell
 * user when Shizuku was started over ADB, root when it was started with root. Without
 * Shizuku, live root runs it through `su 2000`; without either, Local ADB runs it with `adb shell`.
 */
internal object ShellUserServer {
    const val SOCKET = "shell-user.sock"
    const val PREF_SHIZUKU = "shizuku_feature_shell_user"
    const val PREF_ROOT = "root_feature_shell_user"
    private const val TAG = "CoveyShellUser"
    private const val FRAME_MAX = 1 shl 20

    private var listener: LocalServerSocket? = null

    @Synchronized
    fun start(context: Context) {
        if (listener != null) return
        val app = context.applicationContext
        val path = File(CoreRuntime.stateDir(app), SOCKET)
        val socket = LocalSocket(LocalSocket.SOCKET_STREAM)
        try {
            path.delete()
            socket.bind(LocalSocketAddress(path.path, LocalSocketAddress.Namespace.FILESYSTEM))
            android.system.Os.chmod(path.path, 384) // 0600
            val server = LocalServerSocket(socket.fileDescriptor)
            listener = server
            thread(name = "covey-shell-user", isDaemon = true) {
                try {
                    // LocalServerSocket borrows the descriptor. Keep its owner alive while accepting.
                    socket.use { server.use { acceptLoop(app, server) } }
                } catch (e: Exception) {
                    Log.w(TAG, "could not close shell-user listener: ${e.message}")
                } finally {
                    synchronized(this) {
                        path.delete()
                        listener = null
                    }
                }
            }
        } catch (e: Exception) {
            runCatching { socket.close() }
            path.delete()
            listener = null
            Log.w(TAG, "shell-user socket unavailable: ${e.message}")
        }
    }

    private fun acceptLoop(app: Context, server: LocalServerSocket) {
        while (true) {
            val client = try { server.accept() } catch (e: Exception) {
                Log.w(TAG, "shell-user listener stopped: ${e.message}")
                return
            }
            val uid = try { client.peerCredentials.uid } catch (_: Exception) { -1 }
            if (uid != AndroidProcess.myUid()) {
                Log.w(TAG, "refused shell-user connection from uid $uid")
                try { client.close() } catch (_: Exception) {}
                continue
            }
            thread(name = "covey-shell-user-client", isDaemon = true) {
                try { serve(app, client) } catch (_: Exception) {} finally {
                    try { client.close() } catch (_: Exception) {}
                }
            }
        }
    }

    private class Frames(private val out: OutputStream) {
        @Synchronized
        fun send(kind: Char, payload: ByteArray, len: Int = payload.size) {
            val hdr = byteArrayOf(
                kind.code.toByte(),
                (len ushr 24).toByte(), (len ushr 16).toByte(), (len ushr 8).toByte(), len.toByte(),
            )
            out.write(hdr)
            out.write(payload, 0, len)
            out.flush()
        }

        fun exit(code: Int) = send('C', byteArrayOf(
            (code ushr 24).toByte(), (code ushr 16).toByte(), (code ushr 8).toByte(), code.toByte(),
        ))
    }

    private fun readFrame(input: DataInputStream): Pair<Char, ByteArray> {
        val kind = input.readUnsignedByte().toChar()
        val len = input.readInt()
        require(len in 0..FRAME_MAX) { "frame too large" }
        val payload = ByteArray(len)
        input.readFully(payload)
        return kind to payload
    }

    private fun serve(app: Context, client: LocalSocket) {
        val input = DataInputStream(BufferedInputStream(client.inputStream))
        val frames = Frames(client.outputStream)
        val (kind, raw) = readFrame(input)
        if (kind != 'R') return
        val req = JSONObject(String(raw))
        val argvJson = req.optJSONArray("argv")
        val argv = (0 until (argvJson?.length() ?: 0)).map { argvJson!!.getString(it) }
        val script = buildScript(argv, req.optString("cwd"))

        val (proc, mode) = try {
            launch(app, script)
        } catch (e: Exception) {
            frames.send('F', (e.message ?: "could not start the command").toByteArray())
            frames.exit(1)
            return
        }
        // Which access runs it ("shizuku", "root" or "adb"); clients that do not know the frame
        // skip it (shudo), and the agent's device readout reports it.
        mode.toByteArray().let { frames.send('M', it, it.size) }
        val pumps = listOf(
            pump(proc.inputStream) { b, n -> frames.send('O', b, n) },
            pump(proc.errorStream) { b, n -> frames.send('X', b, n) },
        )
        // Client frames: stdin, stdin closed, or Ctrl-C. A dropped client stops the command.
        val reader = thread(name = "covey-shell-user-stdin", isDaemon = true) {
            val stdin = proc.outputStream
            try {
                while (true) {
                    val (k, payload) = readFrame(input)
                    when (k) {
                        'I' -> { stdin.write(payload); stdin.flush() }
                        'E' -> try { stdin.close() } catch (_: Exception) {}
                        'K' -> proc.destroy()
                    }
                }
            } catch (_: Exception) {
                if (isAlive(proc)) proc.destroy()
            }
        }
        val code = try { proc.waitFor() } catch (_: InterruptedException) { 1 }
        pumps.forEach { it.join(2000) }
        try { frames.exit(code) } catch (_: Exception) {}
        reader.interrupt()
    }

    private fun isAlive(proc: Process): Boolean = try {
        proc.exitValue(); false
    } catch (_: IllegalThreadStateException) { true }

    private fun pump(stream: InputStream, send: (ByteArray, Int) -> Unit): Thread =
        thread(name = "covey-shell-user-out", isDaemon = true) {
            val buf = ByteArray(32 * 1024)
            try {
                while (true) {
                    val n = stream.read(buf)
                    if (n < 0) break
                    if (n > 0) send(buf, n)
                }
            } catch (_: Exception) {}
        }

    /** Starts [script] through Shizuku, or root as uid 2000, as the user's settings allow. */
    private fun launch(app: Context, script: String): Pair<Process, String> {
        val prefs = app.getSharedPreferences("covey-settings", Context.MODE_PRIVATE)
        val running = try { Shizuku.pingBinder() } catch (_: Exception) { false }
        val granted = running && try {
            Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED
        } catch (_: Exception) { false }
        // Shizuku access counts as on once granted, as in Settings, unless it was turned off there.
        val shizukuOn = granted && prefs.getBoolean("shizuku_enabled", true)
        if (shizukuOn && prefs.getBoolean(PREF_SHIZUKU, true)) {
            val method = Shizuku::class.java.getDeclaredMethod(
                "newProcess", Array<String>::class.java, Array<String>::class.java, String::class.java,
            ).apply { isAccessible = true }
            return method.invoke(null, arrayOf("/system/bin/sh", "-c", script), null, null) as Process to "shizuku"
        }
        if (prefs.getBoolean("root_enabled", false) && prefs.getBoolean(PREF_ROOT, true) && rootLive()) {
            return ProcessBuilder("su", "2000", "-c", script).start() to "root"
        }
        // Standard mode: Settings > Local ADB keeps an adb connection to this phone. A Shell-user
        // commands switch turned off under Shizuku or Root features also keeps this path closed.
        val turnedOff = (shizukuOn && !prefs.getBoolean(PREF_SHIZUKU, true)) ||
            (prefs.getBoolean("root_enabled", false) && !prefs.getBoolean(PREF_ROOT, true))
        if (!turnedOff) SelfAdb.shellProcess(app, script)?.let { return it to "adb" }
        throw IllegalStateException(refusal(running, granted, shizukuOn, prefs.getBoolean("root_enabled", false)))
    }

    private fun rootLive(): Boolean {
        var child: Process? = null
        return try {
            child = ProcessBuilder("su", "-c", "id -u").start()
            child.waitFor(3, TimeUnit.SECONDS) && child.exitValue() == 0 &&
                child.inputStream.bufferedReader().use { it.readText().trim() } == "0"
        } catch (_: Exception) {
            false
        } finally {
            child?.destroyForcibly()
        }
    }

    internal fun refusal(running: Boolean, granted: Boolean, shizukuOn: Boolean, rootOn: Boolean): String = when {
        shizukuOn -> "Shell-user commands are off in Settings > Shizuku features"
        granted -> "Shizuku access is off in Covey's Settings"
        running -> "allow Covey in Shizuku (Settings > Shizuku access), or turn on Root access"
        rootOn -> "root is not available now, Shizuku is not running and Local ADB is not connected"
        else -> "start Shizuku and allow Covey, turn on Root access, or turn on Local ADB in Covey's Settings"
    }

    /** `cd` to the caller's directory when the shell user can enter it, then run argv (or a shell). */
    internal fun buildScript(argv: List<String>, cwd: String): String {
        val cd = if (cwd.isNotEmpty()) "cd ${shellQuote(cwd)} 2>/dev/null || cd /data/local/tmp; " else "cd /data/local/tmp; "
        val command = if (argv.isEmpty()) "exec /system/bin/sh -i" else "exec " + argv.joinToString(" ") { shellQuote(it) }
        return cd + command
    }

    internal fun shellQuote(s: String): String = "'" + s.replace("'", "'\\''") + "'"
}
