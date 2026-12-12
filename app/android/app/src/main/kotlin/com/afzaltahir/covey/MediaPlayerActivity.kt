package com.afzaltahir.covey

import android.app.Activity
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.WindowManager
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.MediaController
import android.widget.ProgressBar
import android.widget.TextView
import android.widget.VideoView
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.Executors

/**
 * Built-in video and audio player. It plays the app's token-protected loopback
 * stream, so vault media decrypts only the chunks the player requests. It uses
 * the platform VideoView and needs no extra libraries or permissions.
 * A paired device's file streams through `stream-serve`; then "Keep whole
 * file" saves it (XXH64-checked against the source) while playback goes on.
 */
class MediaPlayerActivity : Activity() {
    private lateinit var video: VideoView
    private var position = 0
    private val io = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var statusUrl: String? = null
    private var keepStatus: TextView? = null
    private var keepButton: TextView? = null
    private var polling = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val url = intent.getStringExtra(EXTRA_URL)
        if (url == null || !url.startsWith("http://127.0.0.1:")) {
            finish()
            return
        }
        val title = intent.getStringExtra(EXTRA_TITLE).orEmpty()
        val audio = intent.getBooleanExtra(EXTRA_AUDIO, false)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        val frame = FrameLayout(this).apply { setBackgroundColor(Color.BLACK) }
        video = VideoView(this)
        frame.addView(video, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT, Gravity.CENTER))
        val label = TextView(this).apply {
            text = title
            setTextColor(Color.WHITE)
            textSize = if (audio) 20f else 14f
            gravity = Gravity.CENTER
            setPadding(32, 48, 32, 32)
        }
        frame.addView(label, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT,
            if (audio) Gravity.CENTER else Gravity.TOP))
        val spinner = ProgressBar(this)
        frame.addView(spinner, FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.CENTER))
        setContentView(frame)
        val controller = MediaController(this)
        controller.setAnchorView(video)
        video.setMediaController(controller)
        video.setOnPreparedListener {
            spinner.visibility = View.GONE
            if (!audio) label.visibility = View.GONE
            video.seekTo(savedInstanceState?.getInt(STATE_POSITION) ?: 0)
            video.start()
            controller.show(if (audio) 0 else 3000)
        }
        video.setOnErrorListener { _, what, extra ->
            spinner.visibility = View.GONE
            label.visibility = View.VISIBLE
            label.text = "$title\n\nThis format cannot be played here ($what/$extra). Export it to open it in another app."
            true
        }
        frame.setOnClickListener { if (controller.isShowing) controller.hide() else controller.show() }
        addKeepControls(frame)
        video.setVideoURI(Uri.parse(url))
    }

    private fun loopback(value: String?) = value?.takeIf { it.startsWith("http://127.0.0.1:") }

    /** "Keep whole file" for streamed paired-device files. */
    private fun addKeepControls(frame: FrameLayout) {
        val keepUrl = loopback(intent.getStringExtra(EXTRA_KEEP_URL)) ?: return
        statusUrl = loopback(intent.getStringExtra(EXTRA_STATUS_URL)) ?: return
        val panel = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.END
            setPadding(24, 24, 24, 24)
        }
        val button = TextView(this).apply {
            text = "Keep whole file"
            setTextColor(Color.WHITE)
            textSize = 15f
            setPadding(40, 22, 40, 22)
            background = android.graphics.drawable.GradientDrawable().apply {
                cornerRadius = 48f
                setColor(Color.argb(170, 40, 40, 40))
                setStroke(2, Color.argb(200, 255, 255, 255))
            }
            isClickable = true
            isFocusable = true
            setOnClickListener {
                isEnabled = false
                request("POST", keepUrl) { json -> showKeep(json); poll() }
            }
        }
        val status = TextView(this).apply {
            setTextColor(Color.WHITE)
            setShadowLayer(4f, 0f, 0f, Color.BLACK)
            textSize = 13f
            visibility = View.GONE
        }
        panel.addView(button, LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT))
        panel.addView(status, LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply { topMargin = 16 })
        frame.addView(panel, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.BOTTOM or Gravity.END).apply {
            bottomMargin = 160
        })
        keepButton = button
        keepStatus = status
        // A save started earlier (or from the desktop) shows at once.
        request("GET", statusUrl!!) { json -> if (json.optJSONObject("keep")?.optString("state") != "idle") { showKeep(json); poll() } }
    }

    private fun request(method: String, url: String, done: (JSONObject) -> Unit) {
        io.execute {
            val json = try {
                val conn = URL(url).openConnection() as HttpURLConnection
                conn.requestMethod = method
                conn.connectTimeout = 5000
                conn.readTimeout = 15000
                val body = (if (conn.responseCode < 300) conn.inputStream else conn.errorStream)?.bufferedReader()?.use { it.readText() }.orEmpty()
                conn.disconnect()
                JSONObject(body.ifEmpty { "{}" })
            } catch (e: Exception) {
                JSONObject().put("error", e.message ?: "stream server unavailable")
            }
            main.post { if (!isFinishing && !isDestroyed) done(json) }
        }
    }

    private fun poll() {
        if (polling) return
        polling = true
        val url = statusUrl ?: return
        val tick = object : Runnable {
            override fun run() {
                if (isFinishing || isDestroyed) return
                request("GET", url) { json ->
                    val state = showKeep(json)
                    if (state == "downloading" || state == "verifying") main.postDelayed(this, 700) else polling = false
                }
            }
        }
        main.postDelayed(tick, 700)
    }

    /** Shows the save state and returns it. */
    private fun showKeep(json: JSONObject): String {
        val keep = json.optJSONObject("keep")
        val state = keep?.optString("state").orEmpty()
        val size = json.optLong("size")
        val done = keep?.optLong("done") ?: 0L
        val label = keepStatus ?: return state
        label.visibility = View.VISIBLE
        label.text = when {
            keep == null -> "Not saved: ${json.optString("error", "stream server unavailable")}"
            state == "downloading" -> "Saving whole file… ${if (size > 0) done * 100 / size else 0}% (${mib(done)} of ${mib(size)})"
            state == "verifying" -> "Checking XXH64 against the source…"
            state == "saved" -> "Saved to ${keep.optString("path")}\nXXH64 ${keep.optString("xxh64")} matches the source"
            state == "failed" -> "Not saved: ${keep.optString("error")}"
            else -> ""
        }
        keepButton?.isEnabled = state == "failed" || state == "idle" || keep == null
        keepButton?.alpha = if (keepButton?.isEnabled == true) 1f else 0.5f
        keepButton?.visibility = if (state == "saved") View.GONE else View.VISIBLE
        return state
    }

    private fun mib(bytes: Long) = String.format(java.util.Locale.US, "%.1f MiB", bytes / 1048576.0)

    override fun onPause() {
        super.onPause()
        if (::video.isInitialized) {
            position = video.currentPosition
            video.pause()
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putInt(STATE_POSITION, if (::video.isInitialized) video.currentPosition else position)
    }

    override fun onDestroy() {
        if (::video.isInitialized) video.stopPlayback()
        main.removeCallbacksAndMessages(null)
        io.shutdown()
        super.onDestroy()
    }

    companion object {
        const val EXTRA_URL = "url"
        const val EXTRA_TITLE = "title"
        const val EXTRA_AUDIO = "audio"
        const val EXTRA_STATUS_URL = "statusUrl"
        const val EXTRA_KEEP_URL = "keepUrl"
        private const val STATE_POSITION = "position"
    }
}
