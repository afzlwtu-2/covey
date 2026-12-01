package dev.devicebridge.devicebridge

import android.content.Context
import android.media.MediaCodec
import android.media.MediaFormat
import android.os.Build
import android.os.SystemClock
import android.util.Log
import android.view.Surface
import io.flutter.view.TextureRegistry
import org.json.JSONObject
import java.io.DataInputStream
import java.io.EOFException
import java.io.OutputStream
import java.util.concurrent.ConcurrentHashMap

/**
 * Remote desktop viewer. `bridge-cli desktop attach` runs the db-rd/1 protocol
 * and writes framed messages; this class decodes video with a low-latency
 * MediaCodec straight into a Flutter texture and forwards status to Dart.
 * Input arrives from Dart as JSON lines for the CLI's stdin. Video never
 * crosses into Dart.
 */
class DesktopViewer(
    private val context: Context,
    private val textures: TextureRegistry,
    private val emit: (Map<String, Any?>) -> Unit,
) {
    private companion object {
        const val TAG = "DeviceBridge.Desktop"
        const val MSG_HELLO = 1
        const val MSG_CONFIG = 2
        const val MSG_VIDEO = 3
        const val MSG_CLIP = 7
        const val MSG_CURSOR = 11
        const val MSG_AUDIO = 12
        const val MSG_BYE = 10
        const val MSG_STATUS = 64
        const val MAX_PAYLOAD = 8 shl 20
    }

    private inner class Session(val id: Long, val entry: TextureRegistry.SurfaceTextureEntry, val process: Process) {
        val surface = Surface(entry.surfaceTexture())
        val stdin: OutputStream = process.outputStream
        @Volatile var codec: MediaCodec? = null
        @Volatile var closed = false
        var width = 0
        var height = 0
        val queuedAt = ConcurrentHashMap<Long, Long>() // pts -> elapsed ms when queued
        @Volatile var decodeMs = 0
        var lastDecodeReport = 0L
        val inputs = java.util.concurrent.LinkedBlockingQueue<Int>()
        // Codec callbacks run here, not on the busy Flutter main thread.
        val codecThread = android.os.HandlerThread("DeviceBridge desktop codec").apply { start() }

        fun send(line: String) {
            if (closed) return
            try {
                synchronized(stdin) {
                    stdin.write(line.toByteArray())
                    stdin.write('\n'.code)
                    stdin.flush()
                }
            } catch (_: Exception) {}
        }

        fun event(type: String, data: Map<String, Any?> = emptyMap()) =
            emit(mapOf("session" to id, "type" to type) + data)

        fun startDecoder(w: Int, h: Int) {
            stopDecoder()
            width = w
            height = h
            entry.surfaceTexture().setDefaultBufferSize(w, h)
            // Level 2: low latency; level 1: room for the host to rotate
            // (adaptive playback up to the long side both ways); level 0: plain.
            fun format(level: Int) = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, w, h).apply {
                if (level >= 1) {
                    setInteger(MediaFormat.KEY_MAX_WIDTH, maxOf(w, h))
                    setInteger(MediaFormat.KEY_MAX_HEIGHT, maxOf(w, h))
                }
                if (level >= 2) {
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) setInteger(MediaFormat.KEY_LOW_LATENCY, 1)
                    setInteger(MediaFormat.KEY_PRIORITY, 0) // realtime
                }
            }
            val c = MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
            val callback = object : MediaCodec.Callback() {
                override fun onInputBufferAvailable(codec: MediaCodec, index: Int) {
                    inputs.add(index)
                }
                override fun onOutputBufferAvailable(codec: MediaCodec, index: Int, info: MediaCodec.BufferInfo) {
                    // Render immediately: the newest frame always wins.
                    try { codec.releaseOutputBuffer(index, true) } catch (_: Exception) { return }
                    queuedAt.remove(info.presentationTimeUs)?.let { at ->
                        decodeMs = (SystemClock.elapsedRealtime() - at).toInt()
                    }
                    val now = SystemClock.elapsedRealtime()
                    if (now - lastDecodeReport > 1000) {
                        lastDecodeReport = now
                        send("{\"t\":\"decode_ms\",\"decode_ms\":$decodeMs}")
                    }
                }
                override fun onError(codec: MediaCodec, e: MediaCodec.CodecException) {
                    Log.w(TAG, "decoder error", e)
                    send("{\"t\":\"keyframe\"}")
                }
                override fun onOutputFormatChanged(codec: MediaCodec, format: MediaFormat) {
                    val fw = format.getInteger(MediaFormat.KEY_WIDTH)
                    val fh = format.getInteger(MediaFormat.KEY_HEIGHT)
                    event("size", mapOf("width" to fw, "height" to fh))
                }
            }
            c.setCallback(callback, android.os.Handler(codecThread.looper))
            // Some decoders (software, emulators) reject optional keys; they
            // still render immediately because each frame is released as soon
            // as it is decoded.
            for (level in 2 downTo 0) {
                try {
                    c.configure(format(level), surface, null, 0)
                    break
                } catch (e: Exception) {
                    if (level == 0) throw e
                    Log.i(TAG, "decoder rejected settings level $level: ${e.message}")
                    c.reset()
                    c.setCallback(callback, android.os.Handler(codecThread.looper))
                }
            }
            c.start()
            codec = c
        }

        fun stopDecoder() {
            codec?.let { runCatching { it.stop() }; runCatching { it.release() } }
            codec = null
            inputs.clear()
        }

        fun decode(key: Boolean, pts: Long, data: ByteArray, offset: Int, length: Int) {
            val c = codec ?: return
            val index = inputs.poll(200, java.util.concurrent.TimeUnit.MILLISECONDS) ?: run {
                // The decoder is behind; skip and resync on a keyframe.
                send("{\"t\":\"keyframe\"}")
                return
            }
            try {
                val buf = c.getInputBuffer(index) ?: return
                buf.clear()
                buf.put(data, offset, length)
                queuedAt[pts] = SystemClock.elapsedRealtime()
                if (queuedAt.size > 120) queuedAt.clear()
                c.queueInputBuffer(index, 0, length, pts, if (key) MediaCodec.BUFFER_FLAG_KEY_FRAME else 0)
            } catch (e: Exception) {
                Log.w(TAG, "queue failed", e)
            }
        }

        /** Created on the first sound packet. */
        @Volatile var audio: OpusPlayer? = null

        fun close() {
            if (closed) return
            send("{\"t\":\"bye\"}")
            closed = true
            stopDecoder()
            audio?.close()
            runCatching { process.outputStream.close() }
            runCatching { process.destroy() }
            codecThread.quitSafely()
            // Flutter textures must be released on the main thread.
            mainHandler.post {
                surface.release()
                entry.release()
            }
        }
    }

    private val sessions = ConcurrentHashMap<Long, Session>()
    private val mainHandler = android.os.Handler(android.os.Looper.getMainLooper())

    /** Starts a session and returns its texture ID. */
    fun start(arguments: List<String>): Long {
        val entry = textures.createSurfaceTexture()
        val process = try {
            CoreRuntime.startStream(context, arguments)
        } catch (e: Exception) {
            entry.release()
            throw e
        }
        val session = Session(entry.id(), entry, process)
        sessions[session.id] = session
        Thread({ readLoop(session) }, "DeviceBridge desktop ${session.id}").apply { isDaemon = true }.start()
        Thread({
            val err = runCatching { process.errorStream.bufferedReader().readText() }.getOrDefault("")
            if (err.isNotBlank()) {
                Log.w(TAG, "attach: ${err.takeLast(1000)}")
                session.event("log", mapOf("text" to err.takeLast(2000)))
            }
        }, "DeviceBridge desktop log").apply { isDaemon = true }.start()
        return session.id
    }

    fun send(id: Long, line: String) {
        sessions[id]?.send(line)
    }

    fun stop(id: Long) {
        sessions.remove(id)?.close()
    }

    fun stopAll() {
        sessions.keys.toList().forEach(::stop)
    }

    private fun readLoop(s: Session) {
        val input = DataInputStream(s.process.inputStream.buffered(256 shl 10))
        var reason: String? = null
        var buf = ByteArray(256 shl 10)
        var hello = JSONObject()
        try {
            while (!s.closed) {
                val kind = input.readUnsignedByte()
                val len = input.readInt()
                if (len < 0 || len > MAX_PAYLOAD) throw IllegalStateException("bad frame length $len")
                if (buf.size < len) buf = ByteArray(maxOf(len, buf.size * 2))
                input.readFully(buf, 0, len)
                when (kind) {
                    MSG_VIDEO -> {
                        if (len < 9) continue
                        val key = (buf[0].toInt() and 1) != 0
                        var pts = 0L
                        for (i in 1..8) pts = (pts shl 8) or (buf[i].toLong() and 0xff)
                        s.decode(key, pts, buf, 9, len - 9)
                    }
                    MSG_HELLO -> {
                        hello = JSONObject(String(buf, 0, len))
                        s.event("hello", jsonMap(hello))
                    }
                    MSG_CONFIG -> {
                        val cfg = JSONObject(String(buf, 0, len))
                        var w = cfg.optInt("width")
                        var h = cfg.optInt("height")
                        if (w <= 0 || h <= 0) {
                            w = hello.optInt("screen_width", 1920)
                            h = hello.optInt("screen_height", 1080)
                        }
                        if (s.codec == null || w != s.width || h != s.height) s.startDecoder(w, h)
                        s.event("config", jsonMap(cfg))
                    }
                    MSG_STATUS -> s.event("status", jsonMap(JSONObject(String(buf, 0, len))))
                    MSG_CLIP -> s.event("clip", mapOf("text" to String(buf, 0, len, Charsets.UTF_8)))
                    MSG_CURSOR -> s.event("cursor", jsonMap(JSONObject(String(buf, 0, len))))
                    MSG_AUDIO -> if (len > 8) {
                        val player = s.audio ?: OpusPlayer().also { s.audio = it }
                        player.push(buf.copyOfRange(8, len))
                    }
                    MSG_BYE -> {
                        reason = JSONObject(String(buf, 0, len)).optString("reason")
                        break
                    }
                }
            }
        } catch (_: EOFException) {
        } catch (e: Exception) {
            if (!s.closed) reason = e.message
        }
        Log.i(TAG, "session ${s.id} ended: ${reason ?: "stream closed"}")
        if (!s.closed) {
            s.event("closed", mapOf("reason" to (reason ?: "The remote desktop session ended.")))
            sessions.remove(s.id)
            s.close()
        }
    }

    private fun jsonMap(o: JSONObject): Map<String, Any?> {
        val out = HashMap<String, Any?>()
        for (k in o.keys()) {
            out[k] = when (val v = o.get(k)) {
                JSONObject.NULL -> null
                is org.json.JSONArray -> (0 until v.length()).map { v.get(it) }
                is JSONObject -> jsonMap(v)
                else -> v
            }
        }
        return out
    }
}
