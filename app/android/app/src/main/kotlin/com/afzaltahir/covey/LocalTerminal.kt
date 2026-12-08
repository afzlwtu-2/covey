package com.afzaltahir.covey

import android.app.Activity
import android.util.Base64
import org.json.JSONObject
import java.io.BufferedReader
import java.io.BufferedWriter
import java.io.File
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/** Multi-session local PTY shell manager (fish / bash / sh) targeting the app-private terminal prefix. */
internal class LocalTerminal(
    private val activity: Activity,
    private val allowDetached: () -> Boolean,
    private val emit: (String) -> Unit
) {
    private val requests = Executors.newSingleThreadExecutor()
    private val streams = Executors.newCachedThreadPool()
    private val sessions = ConcurrentHashMap<String, Session>()
    private val starts = ConcurrentHashMap<String, AtomicBoolean>()
    private val detached = DetachedTerminal(activity.applicationContext)
    @Volatile private var closed = false

    // While the terminal is not in front (another tab, or Covey in the background) output is
    // held here instead of waking the Flutter UI for every chunk; the shells keep running. All
    // three are touched on the UI thread only.
    private var screenShown = true
    private var activityShown = true
    private val foreground get() = screenShown && activityShown
    private val held = LinkedHashMap<String, ArrayDeque<String>>()
    private val heldBytes = HashMap<String, Int>()
    private val trimmed = HashSet<String>()

    /** Delivers [frame] for [sessionId] now, or holds it while the terminal is not in front. */
    private fun deliver(sessionId: String, frame: String, directoryReply: Boolean = false) {
        activity.runOnUiThread {
            if (closed) return@runOnUiThread
            if (foreground || directoryReply) {
                emit(frame)
                return@runOnUiThread
            }
            val queue = held.getOrPut(sessionId) { ArrayDeque() }
            queue.addLast(ringHeldBells(sessionId, frame))
            var bytes = (heldBytes[sessionId] ?: 0) + frame.length
            // Keep the newest output; state frames (ready, closed) are tiny and always kept.
            while (bytes > HELD_LIMIT_CHARS && queue.size > 1) {
                val index = queue.indexOfFirst { it.contains("\"data\"") }
                if (index < 0) break
                bytes -= queue.removeAt(index).length
                trimmed.add(sessionId)
            }
            heldBytes[sessionId] = bytes
        }
    }

    // Bells in held output still alert: they are sent at once (at most one a second) and taken
    // out of the held output so they do not ring again when it is drawn. A bell that ends an OSC
    // sequence (a window title) is a terminator, not an alert. UI thread only.
    private val bellState = HashMap<String, Int>()
    private val lastBell = HashMap<String, Long>()

    private fun ringHeldBells(sessionId: String, frame: String): String {
        if (!frame.contains("\"data\"")) return frame
        val json = runCatching { JSONObject(frame) }.getOrNull() ?: return frame
        val bytes = runCatching { Base64.decode(json.optString("data"), Base64.DEFAULT) }.getOrNull() ?: return frame
        val kept = java.io.ByteArrayOutputStream(bytes.size)
        var state = bellState[sessionId] ?: 0
        var rang = false
        for (b in bytes) {
            val c = b.toInt() and 0xff
            var bell = false
            when (state) {
                0 -> if (c == 0x1b) state = 1 else if (c == 0x07) bell = true
                1 -> { state = if (c == 0x5d) 2 else if (c == 0x1b) 1 else 0; if (state == 0 && c == 0x07) bell = true }
                2 -> if (c == 0x07 || c == 0x18 || c == 0x1a) state = 0 else if (c == 0x1b) state = 3
                else -> state = if (c == 0x5d) 2 else if (c == 0x1b) 1 else 0
            }
            if (bell) rang = true else kept.write(c)
        }
        bellState[sessionId] = state
        if (!rang) return frame
        val now = android.os.SystemClock.elapsedRealtime()
        if (now - (lastBell[sessionId] ?: 0L) >= 1000L) {
            lastBell[sessionId] = now
            emit(JSONObject().put("session_id", sessionId).put("bell", true).toString())
        }
        return json.put("data", Base64.encodeToString(kept.toByteArray(), Base64.NO_WRAP)).toString()
    }

    /** The terminal screen is the visible tab (set by the Flutter UI). */
    fun setScreenShown(value: Boolean) = updateShown { screenShown = value }

    /** Covey's window is visible (onStart / onStop). */
    fun setActivityShown(value: Boolean) = updateShown { activityShown = value }

    private fun updateShown(change: () -> Unit) {
        activity.runOnUiThread {
            if (closed) return@runOnUiThread
            change()
            if (!foreground) return@runOnUiThread
            for ((sessionId, queue) in held) {
                if (trimmed.remove(sessionId)) {
                    val notice = "\r\n\u001b[2m[Older output from while the terminal was hidden was dropped]\u001b[0m\r\n"
                    emit(JSONObject().put("session_id", sessionId).put("data",
                        Base64.encodeToString(notice.toByteArray(Charsets.UTF_8), Base64.NO_WRAP)).toString())
                }
                for (frame in queue) emit(frame)
            }
            held.clear()
            heldBytes.clear()
            trimmed.clear()
            bellState.clear() // drawn output is not followed; the next hold starts outside any sequence
        }
    }

    private companion object {
        /** About 1 MiB of base64-framed output per hidden session. */
        const val HELD_LIMIT_CHARS = 1_400_000
    }

    private class Session(
        val reader: BufferedReader,
        val writer: BufferedWriter,
        val closeTransport: () -> Unit,
        val process: Process? = null,
    )

    fun start(sessionId: String, initial: String, finished: (Exception?) -> Unit) {
        val cancelled = AtomicBoolean(false)
        starts.put(sessionId, cancelled)?.set(true)
        requests.execute {
            var startReplied = false
            try {
                check(!closed && !cancelled.get()) { "The terminal screen has closed." }
                sessions.remove(sessionId)?.closeTransport?.invoke()
                val request = JSONObject(initial)
                val reattach = request.optBoolean("reattach")
                val remote = request.optJSONObject("remote") != null
                val detachedAllowed = allowDetached()
                check(!reattach || detachedAllowed) { "Background terminal persistence is unavailable." }
                if (!reattach) {
                    startReplied = true
                    activity.runOnUiThread { finished(null) }
                }
                val context = activity.applicationContext
                val setupNeeded = !TermuxBootstrap.hasTools(context)
                if (!reattach && setupNeeded) {
                    val emitLine: (String) -> Unit = { line ->
                        val payload = "$line\r\n"
                        val frame = JSONObject().put("session_id", sessionId).put(
                            "data",
                            Base64.encodeToString(payload.toByteArray(Charsets.UTF_8), Base64.NO_WRAP),
                        )
                        deliver(sessionId, frame.toString())
                    }
                    val emitProgress: (String, String, Long?, Long?) -> Unit = { phase, message, bytes, total ->
                        val frame = JSONObject()
                            .put("session_id", sessionId)
                            .put("state", "setup")
                            .put("phase", phase)
                            .put("message", message)
                        if (bytes != null) frame.put("bytes", bytes)
                        if (total != null) frame.put("total", total)
                        deliver(sessionId, frame.toString())
                    }
                    try {
                        TermuxBootstrap.ensureReady(context, emitLine, emitProgress,
                            active = { !closed && !cancelled.get() })
                        emitLine("")
                    } catch (setupError: Exception) {
                        if (closed || cancelled.get()) return@execute
                        if (remote) throw setupError
                        emitLine("\r\n\u001b[33mTermux setup could not finish: ${setupError.message ?: setupError}\u001b[0m")
                        emitLine("Opening the available shell. Reopen Termux to retry tool setup.\r\n")
                    }
                    val launchingFrame = JSONObject()
                        .put("session_id", sessionId)
                        .put("state", "setup")
                        .put("phase", "launching")
                        .put("message", "Starting shell...")
                    deliver(sessionId, launchingFrame.toString())
                }
                if (closed || cancelled.get()) return@execute
                if (TermuxBootstrap.hasTools(context)) {
                    activity.runOnUiThread {
                        if (!closed && !cancelled.get()) TerminalService.keepWorkspace(context)
                    }
                }
                val background = if (detachedAllowed) {
                    try {
                        val socket = detached.attach(sessionId, initial, reattach)
                        Session(socket.inputStream.bufferedReader(), socket.outputStream.bufferedWriter(), socket::close)
                    } catch (failure: Exception) {
                        if (reattach) throw failure
                        val message = "\r\nBackground terminal unavailable. This session runs while Covey is open.\r\n"
                        val frame = JSONObject().put("session_id", sessionId).put("data",
                            Base64.encodeToString(message.toByteArray(), Base64.NO_WRAP))
                        deliver(sessionId, frame.toString())
                        null
                    }
                } else null
                val session = background ?: startAttached(initial)
                if (closed || cancelled.get()) {
                    session.closeTransport()
                    return@execute
                }
                sessions[sessionId] = session
                try {
                    streams.execute {
                        var message: String? = null
                        val proc = session.process
                        val errors = proc?.let {
                            streams.submit<String> {
                                it.errorStream.bufferedReader().use { reader -> reader.readText().takeLast(4096) }
                            }
                        }
                        try {
                            session.reader.useLines { lines ->
                                for (line in lines) {
                                    val tagged = try {
                                        JSONObject(line).put("session_id", sessionId)
                                    } catch (_: Exception) {
                                        null
                                    }
                                    deliver(sessionId, tagged?.toString() ?: line, tagged?.has("directories") == true)
                                }
                            }
                            val code = proc?.waitFor()
                            if (code != null && code != 0) {
                                message = errors?.get().orEmpty().ifBlank { "Termux session ended ($code)." }
                            }
                        } catch (_: Exception) {
                            message = "The Termux session ended."
                        } finally {
                            if (!closed) requests.execute {
                                if (sessions.remove(sessionId, session)) {
                                    val frame = JSONObject()
                                        .put("session_id", sessionId)
                                        .put("state", "closed")
                                    message?.let { frame.put("error", it) }
                                    deliver(sessionId, frame.toString())
                                }
                            }
                            runCatching { session.closeTransport() }
                        }
                    }
                } catch (error: Exception) {
                    sessions.remove(sessionId, session)
                    session.closeTransport()
                    throw error
                }
                if (!startReplied) {
                    startReplied = true
                    activity.runOnUiThread { finished(null) }
                }
            } catch (error: Exception) {
                if (!startReplied) {
                    activity.runOnUiThread { finished(error) }
                } else if (!closed) {
                    val frame = JSONObject()
                        .put("session_id", sessionId)
                        .put("state", "closed")
                        .put("error", error.message ?: "Unable to start terminal session.")
                    deliver(sessionId, frame.toString())
                }
            } finally {
                starts.remove(sessionId, cancelled)
            }
        }
    }

    private fun startAttached(initial: String): Session {
        val context = activity.applicationContext
        val executable = GoBinaryManager.resolve(context, "core")
        val state = File(context.filesDir, "covey").path
        val pb = ProcessBuilder(executable.path, "--state", state, "local-terminal", "-")
        pb.environment()["COVEY_APP_PACKAGE"] = context.packageName
        pb.environment()["COVEY_NATIVE_LIB_DIR"] = context.applicationInfo.nativeLibraryDir
        val proc = pb.start()
        val session = Session(proc.inputStream.bufferedReader(), proc.outputStream.bufferedWriter(), proc::destroy, proc)
        try {
            sendTo(session, initial)
            return session
        } catch (error: Exception) {
            proc.destroy()
            throw error
        }
    }

    fun listDetached(result: (List<String>) -> Unit) {
        requests.execute {
            val ids = detached.ids()
            val allowed = ids.isNotEmpty() && allowDetached()
            if (!allowed) ids.forEach(detached::stop)
            activity.runOnUiThread { result(if (allowed) ids else emptyList()) }
        }
    }

    fun stopDetached() {
        requests.execute { detached.ids().forEach(detached::stop) }
    }

    fun hasSessions(result: (Boolean) -> Unit) {
        requests.execute {
            val active = TerminalService.keepingWorkspace || sessions.isNotEmpty() || detached.ids().isNotEmpty()
            activity.runOnUiThread { result(active) }
        }
    }

    private fun sendTo(session: Session, line: String) {
        check(line.toByteArray(Charsets.UTF_8).size < 65536 && !line.contains('\n')) { "Invalid terminal frame." }
        synchronized(session.writer) {
            session.writer.write(line)
            session.writer.newLine()
            session.writer.flush()
        }
    }

    fun write(sessionId: String, line: String, finished: (Exception?) -> Unit) {
        requests.execute {
            try {
                val session = sessions[sessionId] ?: error("The Termux session is closed.")
                sendTo(session, line)
                activity.runOnUiThread { finished(null) }
            } catch (error: Exception) {
                activity.runOnUiThread { finished(error) }
            }
        }
    }

    fun stop(sessionId: String? = null) {
        if (sessionId == null) starts.values.forEach { it.set(true) } else starts[sessionId]?.set(true)
        requests.execute {
            if (sessionId != null) {
                sessions.remove(sessionId)?.closeTransport?.invoke()
                detached.stop(sessionId)
            } else {
                dropTransports()
                detached.ids().forEach(detached::stop)
            }
        }
    }

    private fun dropTransports() {
        for ((id, session) in sessions.entries) {
            if (sessions.remove(id, session)) runCatching { session.closeTransport() }
        }
    }

    fun close() {
        closed = true
        dropTransports()
        streams.shutdownNow()
        requests.shutdown()
    }
}
