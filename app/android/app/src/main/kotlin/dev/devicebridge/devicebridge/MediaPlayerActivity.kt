package dev.devicebridge.devicebridge

import android.app.Activity
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.WindowManager
import android.widget.FrameLayout
import android.widget.MediaController
import android.widget.ProgressBar
import android.widget.TextView
import android.widget.VideoView

/**
 * Built-in video and audio player. It plays the app's token-protected loopback
 * stream, so vault media decrypts only the chunks the player requests. It uses
 * the platform VideoView and needs no extra libraries or permissions.
 */
class MediaPlayerActivity : Activity() {
    private lateinit var video: VideoView
    private var position = 0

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
        video.setVideoURI(Uri.parse(url))
    }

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
        super.onDestroy()
    }

    companion object {
        const val EXTRA_URL = "url"
        const val EXTRA_TITLE = "title"
        const val EXTRA_AUDIO = "audio"
        private const val STATE_POSITION = "position"
    }
}
