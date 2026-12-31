package com.afzaltahir.covey

import android.content.Context
import android.content.Intent
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.media.projection.MediaProjection
import android.net.LocalServerSocket
import android.net.LocalSocket
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.HandlerThread
import android.os.SystemClock
import android.util.DisplayMetrics
import android.util.Log
import android.view.Display
import android.view.KeyEvent
import android.view.WindowManager
import org.json.JSONObject
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.File
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

/**
 * Shares this phone's screen with paired devices. The Go agent accepts the
 * authenticated /v1/desktop session and connects here over an abstract local
 * socket (peer UID checked); messages use covey-rd/1 framing. Capture is
 * MediaProjection into a hardware H.264 encoder: VBR, keyframes on request,
 * and only a 1 s keepalive frame while the screen is static.
 */
object DesktopHost {
    private const val TAG = "Covey.DesktopHost"
    const val SOCKET = "covey-desktop-host"
    private const val MSG_HELLO = 1
    private const val MSG_CONFIG = 2
    private const val MSG_VIDEO = 3
    private const val MSG_INPUT = 4
    private const val MSG_KEYFRAME = 6
    private const val MSG_CLIP = 7
    private const val MSG_AUDIO = 12
    private const val MAX_CLIP = 1 shl 20
    private const val MSG_BYE = 10
    private const val CONSENT_CHANNEL = "remote-desktop-requests"
    private const val CONSENT_NOTIFICATION = 42

    @Volatile private var server: LocalServerSocket? = null
    @Volatile var enabled = false
        private set

    /** Projection handed over by [DesktopCaptureActivity]. */
    internal val projection = AtomicReference<MediaProjection?>()
    internal var consent: CountDownLatch? = null
    internal var consentError: String? = null

    /** Listens when the owner turned sharing on. Called by the app screen and by the
     *  background service, so a phone shares its screen even when Covey's window has not
     *  been opened since Android restarted the app. */
    fun startIfEnabled(context: Context) {
        if (DeviceSettings.hasAddon(context, "desktop") && DeviceSettings.prefs(context)
                .getBoolean("desktop_host_enabled", false)) start(context)
    }

    fun start(context: Context) {
        if (server != null) return
        enabled = true
        val app = context.applicationContext
        val s = try { LocalServerSocket(SOCKET) } catch (e: Exception) { Log.w(TAG, "listen", e); return }
        server = s
        Thread({
            while (enabled) {
                val sock = try { s.accept() } catch (_: Exception) { break }
                val uid = runCatching { sock.peerCredentials.uid }.getOrDefault(-1)
                if (uid != android.os.Process.myUid()) {
                    runCatching { sock.close() }
                    continue
                }
                Thread({ Session(app, sock).run() }, "Covey desktop host").apply { isDaemon = true }.start()
            }
        }, "Covey desktop listener").apply { isDaemon = true }.start()
    }

    fun stop() {
        enabled = false
        runCatching { server?.close() }
        server = null
    }

    private class Session(private val context: Context, private val sock: LocalSocket) {
        private val input = DataInputStream(sock.inputStream.buffered())
        private val output = DataOutputStream(sock.outputStream.buffered())
        @Volatile private var codec: MediaCodec? = null
        private var display: VirtualDisplay? = null
        private var injector: Injector? = null
        private var audio: DesktopAudioShare? = null
        @Volatile private var closed = false
        private var width = 0
        private var height = 0
        private var cfg = JSONObject()
        private val start = SystemClock.elapsedRealtimeNanos() / 1000
        private val displays = context.getSystemService(DisplayManager::class.java)
        private var watcher: HandlerThread? = null
        private val mainHandler = Handler(android.os.Looper.getMainLooper())
        private val clipboard = context.getSystemService(android.content.ClipboardManager::class.java)
        @Volatile private var lastClip: String? = null
        /** Android lets only the focused app (or keyboard) read the clipboard, so
         *  changes are sent when they are visible to this app. */
        private val clipListener = android.content.ClipboardManager.OnPrimaryClipChangedListener {
            val text = runCatching { clipboard?.primaryClip?.getItemAt(0)?.coerceToText(context)?.toString() }.getOrNull()
            if (!text.isNullOrEmpty() && text != lastClip && text.length <= MAX_CLIP) {
                lastClip = text
                Thread { runCatching { write(MSG_CLIP, text.toByteArray()) } }.start()
            }
        }
        private val rotation = object : DisplayManager.DisplayListener {
            override fun onDisplayChanged(id: Int) { if (id == Display.DEFAULT_DISPLAY) onRotation() }
            override fun onDisplayAdded(id: Int) {}
            override fun onDisplayRemoved(id: Int) {}
        }

        private fun write(kind: Int, payload: ByteArray) = synchronized(output) {
            output.writeByte(kind)
            output.writeInt(payload.size)
            output.write(payload)
            output.flush()
        }

        private fun bye(reason: String) = runCatching { write(MSG_BYE, JSONObject().put("reason", reason).toString().toByteArray()) }

        fun run() {
            try {
                val (kind, payload) = read()
                if (kind != MSG_CONFIG) return
                cfg = JSONObject(String(payload))
                val mp = obtainProjection() ?: return
                startEncoder(mp)
                if (cfg.optBoolean("audio")) {
                    audio = DesktopAudioShare.start(context, mp, cfg.optInt("audio_kbps", 32)) { pts, packet ->
                        val payload = ByteArray(8 + packet.size)
                        for (i in 0 until 8) payload[i] = (pts shr (56 - 8 * i)).toByte()
                        System.arraycopy(packet, 0, payload, 8, packet.size)
                        runCatching { write(MSG_AUDIO, payload) }
                    }
                }
                // Input lands in real screen pixels, whatever the encoded size.
                val screen = realMetrics()
                injector = Injector.create(context, screen.widthPixels, screen.heightPixels)
                watchRotation()
                mainHandler.post { runCatching { clipboard?.addPrimaryClipChangedListener(clipListener) } }
                write(MSG_HELLO, JSONObject()
                    .put("screen_width", width).put("screen_height", height)
                    .put("encoder", codec?.name ?: "mediacodec")
                    .put("inputs", org.json.JSONArray(injector?.inputs ?: emptyList<String>()))
                    .put("clipboard", clipboard != null)
                    .put("audio", audio != null)
                    .toString().toByteArray())
                codec?.let { c -> Thread({ drain(c) }, "Covey desktop encoder").apply { isDaemon = true }.start() }
                while (!closed) {
                    val (k, p) = read()
                    when (k) {
                        MSG_INPUT -> injector?.inject(p)
                        MSG_CLIP -> if (p.size <= MAX_CLIP) {
                            val text = String(p, Charsets.UTF_8)
                            lastClip = text
                            mainHandler.post {
                                runCatching { clipboard?.setPrimaryClip(android.content.ClipData.newPlainText("Covey", text)) }
                            }
                        }
                        MSG_KEYFRAME -> codec?.setParameters(Bundle().apply { putInt(MediaCodec.PARAMETER_KEY_REQUEST_SYNC_FRAME, 0) })
                        MSG_CONFIG -> {
                            val kbps = JSONObject(String(p)).optInt("kbps")
                            if (kbps > 0) codec?.setParameters(Bundle().apply { putInt(MediaCodec.PARAMETER_KEY_VIDEO_BITRATE, kbps * 1000) })
                        }
                        MSG_BYE -> break
                    }
                }
            } catch (e: Exception) {
                // EOF is a normal end (viewer left, or an availability check).
                if (!closed && e !is java.io.EOFException) {
                    Log.i(TAG, "session ended: $e")
                    bye("Screen capture failed on the phone: ${e.message}")
                }
            } finally {
                close()
            }
        }

        private fun read(): Pair<Int, ByteArray> {
            val kind = input.readUnsignedByte()
            val len = input.readInt()
            require(len in 0..(8 shl 20)) { "bad length" }
            val p = ByteArray(len)
            input.readFully(p)
            return kind to p
        }

        /** Asks the user (Standard) or the auto-allowed system (Root/Shizuku) for capture. */
        private fun obtainProjection(): MediaProjection? {
            projection.get()?.let { return it }
            val latch = CountDownLatch(1)
            consent = latch
            consentError = null
            val ask = Intent(context, DesktopCaptureActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_ANIMATION)
            runCatching { context.startActivity(ask) }
            // Root and Shizuku pre-allow capture (PROJECT_MEDIA) and background starts
            // (SYSTEM_ALERT_WINDOW), so Android answers at once. In Standard mode with Covey in
            // the background Android never shows the prompt; after a short wait a
            // notification offers it instead.
            var answered = latch.await(2, TimeUnit.SECONDS)
            val nm = context.getSystemService(android.app.NotificationManager::class.java)
            if (!answered) {
                runCatching {
                    nm.createNotificationChannel(android.app.NotificationChannel(
                        CONSENT_CHANNEL, "Screen sharing requests", android.app.NotificationManager.IMPORTANCE_HIGH))
                    val tap = android.app.PendingIntent.getActivity(context, 0, ask,
                        android.app.PendingIntent.FLAG_IMMUTABLE or android.app.PendingIntent.FLAG_UPDATE_CURRENT)
                    nm.notify(CONSENT_NOTIFICATION, android.app.Notification.Builder(context, CONSENT_CHANNEL)
                        .setSmallIcon(R.drawable.ic_stat_covey)
                        .setContentTitle("A paired device wants to see this screen")
                        .setContentText("Tap to allow screen sharing")
                        .setCategory(android.app.Notification.CATEGORY_CALL)
                        .setContentIntent(tap)
                        .setAutoCancel(true)
                        .setTimeoutAfter(90_000)
                        .build())
                }
                answered = latch.await(88, TimeUnit.SECONDS)
                runCatching { nm.cancel(CONSENT_NOTIFICATION) }
            }
            if (!answered) {
                bye("Nobody allowed screen sharing on the phone.")
                return null
            }
            return projection.get() ?: run {
                bye(consentError ?: "Screen sharing was declined on the phone.")
                null
            }
        }

        private fun realMetrics() = DisplayMetrics().also {
            @Suppress("DEPRECATION")
            context.getSystemService(WindowManager::class.java).defaultDisplay.getRealMetrics(it)
        }

        /**
         * Encoded size for the current orientation. A requested height means
         * the short side ("720p" stays 720 px tall on a landscape screen and
         * 720 px wide on a portrait phone); a requested width is the long side.
         */
        private fun encodedSize(metrics: DisplayMetrics): Pair<Int, Int> {
            var w = metrics.widthPixels
            var h = metrics.heightPixels
            val short = minOf(w, h)
            val long = maxOf(w, h)
            val wantShort = cfg.optInt("height")
            val wantLong = cfg.optInt("width")
            val scale = when {
                wantShort in 1 until short -> wantShort.toDouble() / short
                wantLong in 1 until long -> wantLong.toDouble() / long
                else -> 1.0
            }
            w = (w * scale).toInt()
            h = (h * scale).toInt()
            return (w and 7.inv()) to (h and 7.inv()) // encoders want multiples of 8
        }

        private fun startEncoder(mp: MediaProjection) {
            val metrics = realMetrics()
            val (w, h) = encodedSize(metrics)
            width = w
            height = h
            val c = newEncoder(w, h)
            val surface = c.createInputSurface()
            c.start()
            codec = c
            display = mp.createVirtualDisplay("Covey remote desktop", width, height, metrics.densityDpi,
                DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, surface, null, null)
        }

        private fun newEncoder(width: Int, height: Int): MediaCodec {
            val fps = cfg.optInt("fps", 60).coerceIn(1, 60)
            val kbps = cfg.optInt("kbps", 6000).coerceIn(300, 100_000)
            // Full low-latency settings first; some encoders (software,
            // emulators) reject optional keys, so retry with fewer.
            fun format(level: Int) = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, width, height).apply {
                setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface)
                setInteger(MediaFormat.KEY_BIT_RATE, kbps * 1000)
                setInteger(MediaFormat.KEY_FRAME_RATE, fps)
                setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 10) // keyframes come on request
                setLong(MediaFormat.KEY_REPEAT_PREVIOUS_FRAME_AFTER, 1_000_000) // static screen keepalive
                if (level >= 1) {
                    setInteger(MediaFormat.KEY_BITRATE_MODE, MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_VBR)
                }
                if (level >= 2) {
                    setInteger(MediaFormat.KEY_PRIORITY, 0)
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                        setInteger(MediaFormat.KEY_PREPEND_HEADER_TO_SYNC_FRAMES, 1)
                        setInteger(MediaFormat.KEY_MAX_B_FRAMES, 0)
                    }
                }
            }
            var c = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
            for (level in 2 downTo 0) {
                try {
                    c.configure(format(level), null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
                    return c
                } catch (e: Exception) {
                    Log.i(TAG, "encoder rejected settings level $level: ${e.message}")
                    runCatching { c.release() }
                    c = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
                }
            }
            runCatching { c.release() }
            error("no H.264 encoder accepted the screen size ${width}x$height")
        }

        private fun watchRotation() {
            val t = HandlerThread("Covey desktop rotation").apply { start() }
            watcher = t
            displays.registerDisplayListener(rotation, Handler(t.looper))
        }

        /**
         * The phone turned: restart the encoder at the new orientation so the
         * picture is not letterboxed and touch coordinates stay exact. The new
         * encoder starts with a keyframe carrying the new size; viewers resize
         * from the SPS.
         */
        private fun onRotation() {
            if (closed) return
            val metrics = realMetrics()
            val (w, h) = encodedSize(metrics)
            if (w == width && h == height) return
            val vd = display ?: return
            try {
                val next = newEncoder(w, h)
                val surface = next.createInputSurface()
                next.start()
                val old = codec
                codec = next
                vd.resize(w, h, metrics.densityDpi)
                vd.surface = surface
                width = w
                height = h
                injector?.resize(metrics.widthPixels, metrics.heightPixels)
                old?.let { runCatching { it.stop() }; runCatching { it.release() } }
                Thread({ drain(next) }, "Covey desktop encoder").apply { isDaemon = true }.start()
                Log.i(TAG, "rotated: now ${w}x$h")
            } catch (e: Exception) {
                Log.w(TAG, "rotation", e)
                bye("Screen capture failed after rotation: ${e.message}")
                close()
            }
        }

        private fun drain(c: MediaCodec) {
            val info = MediaCodec.BufferInfo()
            var config: ByteArray? = null
            try {
                while (!closed && codec === c) {
                    val index = c.dequeueOutputBuffer(info, 100_000)
                    if (index < 0) continue
                    val buf = c.getOutputBuffer(index)
                    val data = ByteArray(info.size)
                    buf?.position(info.offset)
                    buf?.get(data)
                    c.releaseOutputBuffer(index, false)
                    if (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG != 0) {
                        config = data
                        continue
                    }
                    val key = info.flags and MediaCodec.BUFFER_FLAG_KEY_FRAME != 0
                    // Keyframes must carry SPS/PPS for a viewer that joins or resyncs.
                    val au = if (key && config != null && !startsWithSps(data)) config!! + data else data
                    val pts = SystemClock.elapsedRealtimeNanos() / 1000 - start
                    val payload = ByteArray(9 + au.size)
                    payload[0] = if (key) 1 else 0
                    for (i in 0 until 8) payload[1 + i] = (pts shr (56 - 8 * i)).toByte()
                    System.arraycopy(au, 0, payload, 9, au.size)
                    write(MSG_VIDEO, payload)
                }
            } catch (e: Exception) {
                // A replaced encoder (rotation) fails here once it is released.
                if (!closed && codec === c) {
                    bye("Screen capture stopped: ${e.message}")
                    close()
                }
            }
        }

        private fun startsWithSps(au: ByteArray): Boolean {
            var i = 0
            while (i + 3 < au.size && i < 64) {
                if (au[i].toInt() == 0 && au[i + 1].toInt() == 0 && au[i + 2].toInt() == 1) return (au[i + 3].toInt() and 0x1f) == 7
                i++
            }
            return false
        }

        fun close() {
            if (closed) return
            closed = true
            runCatching { displays.unregisterDisplayListener(rotation) }
            mainHandler.post { runCatching { clipboard?.removePrimaryClipChangedListener(clipListener) } }
            watcher?.quitSafely()
            runCatching { display?.release() }
            codec?.let { runCatching { it.stop() }; runCatching { it.release() } }
            injector?.close()
            audio?.close()
            runCatching { sock.close() }
            // Keep the projection for the next session only while hosting stays on.
            if (!enabled) projection.getAndSet(null)?.stop()
        }
    }

    /** Turns covey-rd/1 input into events on this phone. */
    internal abstract class Injector(@Volatile var width: Int, @Volatile var height: Int) {
        abstract val inputs: List<String>
        abstract fun inject(payload: ByteArray)
        open fun close() {}

        fun resize(w: Int, h: Int) { width = w; height = h }

        protected fun px(v: Int, size: Int) = v.toFloat() / 65535f * size
        protected fun u16(p: ByteArray, at: Int) = ((p[at].toInt() and 0xff) shl 8) or (p[at + 1].toInt() and 0xff)

        companion object {
            fun create(context: Context, w: Int, h: Int): Injector? {
                val settings = DeviceSettings(context, onPrivilegedAccess = {}) { it() }
                val root = settings.verifyRootEnabled(forceRefresh = false)
                if (root || settings.isShizukuEnabledAndGranted()) {
                    PrivilegedInjector.start(context, root, w, h)?.let { return it }
                }
                return DesktopAccessibilityService.instance?.let { AccessibilityInjector(it, w, h) }
            }
        }
    }

    /** Root/Shizuku: the app_process [InputServer] injects real-time events. */
    private class PrivilegedInjector(private val proc: Process, w: Int, h: Int) : Injector(w, h) {
        override val inputs = listOf("touch", "pointer", "keyboard", "text", "actions")
        private val out = proc.outputStream.bufferedWriter()

        private fun send(line: String) = runCatching { synchronized(out) { out.write(line); out.newLine(); out.flush() } }

        override fun inject(payload: ByteArray) {
            if (payload.isEmpty()) return
            when (payload[0].toInt()) {
                1 -> send("m ${px(u16(payload, 1), width)} ${px(u16(payload, 3), height)}")
                2 -> send("b ${payload[1]} ${if (payload[2].toInt() != 0) 1 else 0} ${px(u16(payload, 3), width)} ${px(u16(payload, 5), height)}")
                3 -> send("w ${u16(payload, 3).toShort()}")
                4 -> evdevToKeycode(u16(payload, 1))?.let { send("k $it ${if (payload[3].toInt() != 0) 1 else 0}") }
                5 -> send("x " + String(payload, 1, payload.size - 1).replace('\n', ' '))
                6 -> send("t ${payload[2]} ${payload[1]} ${px(u16(payload, 3), width)} ${px(u16(payload, 5), height)}")
                7 -> actionKeycode(payload[1].toInt())?.let { send("k $it 1"); send("k $it 0") }
            }
        }

        override fun close() {
            runCatching { out.close() }
            proc.destroy()
        }

        companion object {
            fun start(context: Context, root: Boolean, w: Int, h: Int): Injector? = try {
                val apk = context.applicationInfo.sourceDir
                val cmd = "CLASSPATH=$apk app_process /system/bin ${InputServer::class.java.name}"
                val proc = if (root) ProcessBuilder("su", "-c", cmd).start() else {
                    val m = rikka.shizuku.Shizuku::class.java.getDeclaredMethod("newProcess",
                        Array<String>::class.java, Array<String>::class.java, String::class.java)
                    m.isAccessible = true
                    m.invoke(null, arrayOf("sh", "-c", cmd), null, null) as Process
                }
                val ready = proc.inputStream.bufferedReader().readLine()
                if (ready == "ready") PrivilegedInjector(proc, w, h) else { proc.destroy(); null }
            } catch (e: Exception) {
                Log.w(TAG, "input server", e)
                null
            }
        }
    }

    /** Standard: gestures and global actions through the opt-in accessibility service. */
    private class AccessibilityInjector(private val service: DesktopAccessibilityService, w: Int, h: Int) : Injector(w, h) {
        override val inputs = listOf("touch", "pointer", "actions", "text")
        private val stroke = ArrayList<FloatArray>()
        private var strokeStart = 0L

        override fun inject(payload: ByteArray) {
            if (payload.isEmpty()) return
            when (payload[0].toInt()) {
                6 -> { // touch: replay the finished stroke as one gesture
                    val x = px(u16(payload, 3), width)
                    val y = px(u16(payload, 5), height)
                    when (payload[2].toInt()) {
                        0 -> { stroke.clear(); strokeStart = SystemClock.uptimeMillis(); stroke += floatArrayOf(x, y) }
                        1 -> if (stroke.size < 500) stroke += floatArrayOf(x, y)
                        2 -> { stroke += floatArrayOf(x, y); service.gesture(stroke.toList(), SystemClock.uptimeMillis() - strokeStart) }
                    }
                }
                2 -> if (payload[1].toInt() == 1) { // left button acts as a finger
                    val x = px(u16(payload, 3), width)
                    val y = px(u16(payload, 5), height)
                    if (payload[2].toInt() != 0) { stroke.clear(); strokeStart = SystemClock.uptimeMillis(); stroke += floatArrayOf(x, y) }
                    else { stroke += floatArrayOf(x, y); service.gesture(stroke.toList(), SystemClock.uptimeMillis() - strokeStart) }
                }
                1 -> if (stroke.isNotEmpty() && stroke.size < 500) stroke += floatArrayOf(px(u16(payload, 1), width), px(u16(payload, 3), height))
                7 -> service.action(payload[1].toInt())
                5 -> service.typeText(String(payload, 1, payload.size - 1))
            }
        }
    }

    private fun actionKeycode(action: Int) = when (action) {
        1 -> KeyEvent.KEYCODE_BACK
        2 -> KeyEvent.KEYCODE_HOME
        3 -> KeyEvent.KEYCODE_APP_SWITCH
        4 -> KeyEvent.KEYCODE_POWER
        5 -> KeyEvent.KEYCODE_VOLUME_UP
        6 -> KeyEvent.KEYCODE_VOLUME_DOWN
        7 -> KeyEvent.KEYCODE_NOTIFICATION
        else -> null
    }

    /** Linux evdev key codes (as sent by viewers) to Android key codes. */
    private val evdev = mapOf(
        1 to KeyEvent.KEYCODE_ESCAPE, 14 to KeyEvent.KEYCODE_DEL, 15 to KeyEvent.KEYCODE_TAB, 28 to KeyEvent.KEYCODE_ENTER,
        57 to KeyEvent.KEYCODE_SPACE, 29 to KeyEvent.KEYCODE_CTRL_LEFT, 97 to KeyEvent.KEYCODE_CTRL_RIGHT,
        42 to KeyEvent.KEYCODE_SHIFT_LEFT, 54 to KeyEvent.KEYCODE_SHIFT_RIGHT, 56 to KeyEvent.KEYCODE_ALT_LEFT,
        100 to KeyEvent.KEYCODE_ALT_RIGHT, 125 to KeyEvent.KEYCODE_META_LEFT, 126 to KeyEvent.KEYCODE_META_RIGHT,
        103 to KeyEvent.KEYCODE_DPAD_UP, 108 to KeyEvent.KEYCODE_DPAD_DOWN, 105 to KeyEvent.KEYCODE_DPAD_LEFT,
        106 to KeyEvent.KEYCODE_DPAD_RIGHT, 102 to KeyEvent.KEYCODE_MOVE_HOME, 107 to KeyEvent.KEYCODE_MOVE_END,
        104 to KeyEvent.KEYCODE_PAGE_UP, 109 to KeyEvent.KEYCODE_PAGE_DOWN, 111 to KeyEvent.KEYCODE_FORWARD_DEL,
        110 to KeyEvent.KEYCODE_INSERT, 58 to KeyEvent.KEYCODE_CAPS_LOCK, 12 to KeyEvent.KEYCODE_MINUS,
        13 to KeyEvent.KEYCODE_EQUALS, 26 to KeyEvent.KEYCODE_LEFT_BRACKET, 27 to KeyEvent.KEYCODE_RIGHT_BRACKET,
        43 to KeyEvent.KEYCODE_BACKSLASH, 39 to KeyEvent.KEYCODE_SEMICOLON, 40 to KeyEvent.KEYCODE_APOSTROPHE,
        41 to KeyEvent.KEYCODE_GRAVE, 51 to KeyEvent.KEYCODE_COMMA, 52 to KeyEvent.KEYCODE_PERIOD, 53 to KeyEvent.KEYCODE_SLASH,
    ) + "qwertyuiop".mapIndexed { i, c -> (16 + i) to (KeyEvent.KEYCODE_A + (c - 'a')) } +
        "asdfghjkl".mapIndexed { i, c -> (30 + i) to (KeyEvent.KEYCODE_A + (c - 'a')) } +
        "zxcvbnm".mapIndexed { i, c -> (44 + i) to (KeyEvent.KEYCODE_A + (c - 'a')) } +
        (1..9).map { (1 + it) to (KeyEvent.KEYCODE_0 + it) } + listOf(11 to KeyEvent.KEYCODE_0) +
        (0..9).map { (59 + it) to (KeyEvent.KEYCODE_F1 + it) } + listOf(87 to KeyEvent.KEYCODE_F11, 88 to KeyEvent.KEYCODE_F12)

    private fun evdevToKeycode(code: Int) = evdev[code]
}
