package com.afzaltahir.covey

// Rings, notifies or vibrates this phone when a paired device asks (to find it), raising the alarm volume to full even in silent mode; any hardware button stops it.

import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.graphics.Color
import android.graphics.Typeface
import android.media.AudioAttributes
import android.media.AudioManager
import android.media.MediaPlayer
import android.media.RingtoneManager
import android.media.VolumeProvider
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.os.Build
import android.os.Bundle
import android.os.FileObserver
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import android.os.VibrationAttributes
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.util.Log
import android.view.Gravity
import android.view.KeyEvent
import android.view.WindowManager
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import org.json.JSONObject
import java.io.File
import java.lang.ref.WeakReference

/**
 * The Covey agent writes each ring request from a paired device into its private inbox
 * (STATE/ring/inbox, see internal/ring); this watcher plays it and removes the file.
 *
 * - ring: the alarm sound on the alarm stream, raised to full volume (it plays in silent and
 *   vibrate mode; Do Not Disturb is lifted only when Covey has Do Not Disturb access), with
 *   vibration and a full-screen page on the lock screen, for up to a minute.
 * - vibrate: a few seconds of vibration that also runs in silent mode, with a silent notification.
 * - notify: an ordinary notification with the phone's notification sound (silent mode applies).
 *
 * Any hardware button stops a ring or a vibration: volume keys reach [RingActivity] when it is in
 * front and a remote-volume MediaSession otherwise (also with the screen off), and the power button
 * is seen as the screen turning off or on. The volume and Do Not Disturb are put back afterwards.
 * Standard, Shizuku and Root behave the same: ordinary audio, vibration and notification APIs.
 */
internal object DeviceRing {
    private const val TAG = "Covey.Ring"
    const val CHANNEL_RING = "device-ring"
    const val CHANNEL_PING = "device-ping"
    const val CHANNEL_SPEECH = "agent-speech"
    const val ACTION_STOP = "com.afzaltahir.covey.STOP_RING"
    private const val NOTIFICATION_ID = 0x52494e47 // "RING"
    private const val RING_MS = 60_000L
    private val VIBRATE_PATTERN = longArrayOf(0, 600, 250, 600, 250, 600, 250, 1200)
    private val RING_PATTERN = longArrayOf(0, 900, 600)

    private val main = Handler(Looper.getMainLooper())
    private var observer: FileObserver? = null
    private var active: Playing? = null
    private var activity: WeakReference<Activity>? = null

    /** What is playing now and what to put back when it stops. */
    private class Playing(
        val mode: String,
        val from: String,
        val startedAt: Long,
        val player: MediaPlayer?,
        val vibrator: Vibrator?,
        val session: MediaSession,
        val receiver: BroadcastReceiver,
        val wakeLock: PowerManager.WakeLock,
        val alarmVolume: Int?,
        val interruptionFilter: Int?,
        val timeout: Runnable,
    )

    /** The notification categories, only while a paired device can use them. */
    fun channels(app: Context) {
        val nm = app.getSystemService(NotificationManager::class.java)
        if (!AddonEntries.notifies(app)) {
            for (id in listOf(CHANNEL_RING, CHANNEL_PING, CHANNEL_SPEECH)) nm.deleteNotificationChannel(id)
            return
        }
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL_RING, "Find this device", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "A paired device rings or vibrates this one; Covey plays the sound itself"
                setSound(null, null)
                enableVibration(false)
                setBypassDnd(true)
                lockscreenVisibility = Notification.VISIBILITY_PUBLIC
            },
        )
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL_PING, "Device notifications", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "A paired device asks for your attention"
            },
        )
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL_SPEECH, "Agent summaries", NotificationManager.IMPORTANCE_LOW).apply {
                description = "What agents said aloud (or would have, with Read aloud off), kept to read later"
            },
        )
    }

    @Synchronized
    fun start(context: Context) {
        if (observer != null) return
        val app = context.applicationContext
        val dir = File(CoreRuntime.stateDir(app), "ring/inbox")
        if (!dir.isDirectory && !dir.mkdirs()) return
        try {
            android.system.Os.chmod(dir.parentFile!!.path, 448) // 0700
            android.system.Os.chmod(dir.path, 448)
        } catch (_: Exception) {}
        channels(app)
        @Suppress("DEPRECATION") // FileObserver(File) needs API 29; minSdk is 28.
        val watcher = object : FileObserver(dir.path, CLOSE_WRITE or MOVED_TO) {
            override fun onEvent(event: Int, path: String?) {
                if (path != null && path.endsWith(".json") && !path.startsWith(".")) take(app, File(dir, path))
            }
        }
        watcher.startWatching()
        observer = watcher
        // Requests that arrived while nothing was watching: play only recent ones.
        dir.listFiles { f -> f.name.endsWith(".json") && !f.name.startsWith(".") }
            ?.sortedBy { it.name }?.forEach { take(app, it) }
    }

    private fun take(context: Context, file: File) {
        val event = try {
            JSONObject(file.readText())
        } catch (_: Exception) {
            null
        }
        file.delete()
        if (event == null) return
        val at = event.optLong("at")
        if (at > 0 && System.currentTimeMillis() - at > 2 * 60_000L) return // stale
        main.post { play(context, event) }
    }

    private fun play(context: Context, event: JSONObject) {
        val mode = event.optString("mode")
        val from = event.optString("from").ifBlank { "A paired device" }
        val message = event.optString("message")
        Log.i(TAG, "$mode from $from")
        when (mode) {
            "stop" -> stop(context, quiet = true)
            "notify" -> notifyOnly(context, from, message)
            "speak" -> {
                // An agent's summary: read aloud where the owner turned Read aloud on for agent
                // chats; the text also stays as a silent notification to read later.
                if (CoveySpeaker.config(context).chats) CoveySpeaker.speak(context, message)
                notifyOnly(context, from, message, title = "Agent on $from", silent = true)
            }
            "ring", "vibrate" -> begin(context, mode, from, message)
        }
    }

    private fun notifyOnly(
        context: Context,
        from: String,
        message: String,
        title: String = "$from wants your attention",
        silent: Boolean = false,
    ) {
        val builder = Notification.Builder(context, if (silent) CHANNEL_SPEECH else CHANNEL_PING)
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle(title)
            .setCategory(Notification.CATEGORY_MESSAGE)
            .setAutoCancel(true)
            .setContentIntent(openApp(context))
        if (message.isNotBlank()) builder.setContentText(message).setStyle(Notification.BigTextStyle().bigText(message))
        post(context, builder.build())
    }

    private fun begin(context: Context, mode: String, from: String, message: String) {
        stop(context, quiet = true)
        val app = context.applicationContext
        val ring = mode == "ring"
        val wakeLock = app.getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "covey:ring")
            .apply { setReferenceCounted(false); acquire(RING_MS + 5_000L) }
        val audio = app.getSystemService(AudioManager::class.java)
        var alarmVolume: Int? = null
        var filter: Int? = null
        var player: MediaPlayer? = null
        if (ring) {
            // Silent and vibrate mode do not mute the alarm stream; full volume makes it heard.
            try {
                val max = audio.getStreamMaxVolume(AudioManager.STREAM_ALARM)
                val now = audio.getStreamVolume(AudioManager.STREAM_ALARM)
                if (now < max) {
                    audio.setStreamVolume(AudioManager.STREAM_ALARM, max, 0)
                    alarmVolume = now
                }
            } catch (e: SecurityException) {
                Log.w(TAG, "cannot raise the alarm volume", e)
            }
            val nm = app.getSystemService(NotificationManager::class.java)
            val current = nm.currentInterruptionFilter
            if (current != NotificationManager.INTERRUPTION_FILTER_ALL &&
                current != NotificationManager.INTERRUPTION_FILTER_UNKNOWN &&
                nm.isNotificationPolicyAccessGranted
            ) {
                nm.setInterruptionFilter(NotificationManager.INTERRUPTION_FILTER_ALL)
                filter = current
            }
            player = alarmPlayer(app)
        }
        val vibrator = vibrator(app)
        vibrate(vibrator, if (ring) VibrationEffect.createWaveform(RING_PATTERN, 0) else VibrationEffect.createWaveform(VIBRATE_PATTERN, -1))
        val session = volumeKeySession(app)
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(c: Context, intent: Intent) {
                val since = SystemClock.elapsedRealtime() - (active?.startedAt ?: 0L)
                // The full-screen page turns the screen on when the ring starts; later changes
                // are the power button.
                when (intent.action) {
                    Intent.ACTION_SCREEN_OFF -> if (since > 1_500) stop(app)
                    Intent.ACTION_SCREEN_ON -> if (since > 3_000) stop(app)
                }
            }
        }
        val screen = IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_SCREEN_ON)
        }
        if (Build.VERSION.SDK_INT >= 33) app.registerReceiver(receiver, screen, Context.RECEIVER_NOT_EXPORTED)
        else app.registerReceiver(receiver, screen)
        val timeout = Runnable { stop(app) }
        active = Playing(mode, from, SystemClock.elapsedRealtime(), player, vibrator, session, receiver, wakeLock, alarmVolume, filter, timeout)
        main.postDelayed(timeout, if (ring) RING_MS else VIBRATE_PATTERN.sum() + 300)
        val stopIntent = PendingIntent.getBroadcast(
            app, 1, Intent(app, DeviceRingReceiver::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val title = if (ring) "$from is looking for this device" else "$from sent a buzz"
        val builder = Notification.Builder(app, CHANNEL_RING)
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle(title)
            .setContentText(message.ifBlank { "Press any button to stop" })
            .setCategory(if (ring) Notification.CATEGORY_ALARM else Notification.CATEGORY_MESSAGE)
            .setVisibility(Notification.VISIBILITY_PUBLIC)
            .setDeleteIntent(stopIntent)
            .addAction(Notification.Action.Builder(null, "Stop", stopIntent).build())
        if (ring) {
            val page = PendingIntent.getActivity(
                app, 2,
                Intent(app, RingActivity::class.java)
                    .putExtra(RingActivity.EXTRA_TITLE, title)
                    .putExtra(RingActivity.EXTRA_MESSAGE, message)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_USER_ACTION),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
            builder.setFullScreenIntent(page, true).setContentIntent(page).setOngoing(true)
        } else {
            builder.setAutoCancel(true).setContentIntent(openApp(app))
        }
        post(app, builder.build())
    }

    /** Stops a ring or vibration and puts the volume and Do Not Disturb back. */
    fun stop(context: Context, quiet: Boolean = false) {
        if (Looper.myLooper() != Looper.getMainLooper()) {
            main.post { stop(context, quiet) }
            return
        }
        val p = active ?: return
        active = null
        main.removeCallbacks(p.timeout)
        try { p.player?.stop() } catch (_: Exception) {}
        p.player?.release()
        p.vibrator?.cancel()
        p.session.isActive = false
        p.session.release()
        try { context.applicationContext.unregisterReceiver(p.receiver) } catch (_: Exception) {}
        val app = context.applicationContext
        p.alarmVolume?.let {
            try {
                app.getSystemService(AudioManager::class.java).setStreamVolume(AudioManager.STREAM_ALARM, it, 0)
            } catch (_: SecurityException) {}
        }
        p.interruptionFilter?.let {
            try {
                app.getSystemService(NotificationManager::class.java).setInterruptionFilter(it)
            } catch (_: SecurityException) {}
        }
        if (p.wakeLock.isHeld) p.wakeLock.release()
        activity?.get()?.finish()
        activity = null
        val nm = app.getSystemService(NotificationManager::class.java)
        if (p.mode == "ring" && !quiet) {
            // Leave a quiet note of who rang.
            post(
                app,
                Notification.Builder(app, CHANNEL_RING)
                    .setSmallIcon(R.drawable.ic_stat_covey)
                    .setContentTitle("${p.from} rang this device")
                    .setAutoCancel(true)
                    .setContentIntent(openApp(app))
                    .build(),
            )
        } else if (p.mode == "ring") {
            nm.cancel(NOTIFICATION_ID)
        }
        Log.i(TAG, "stopped ${p.mode}")
    }

    fun ringing(): Boolean = active != null

    fun attach(page: Activity) {
        if (active == null) page.finish() else activity = WeakReference(page)
    }

    private fun alarmPlayer(context: Context): MediaPlayer? {
        val uri = listOf(RingtoneManager.TYPE_ALARM, RingtoneManager.TYPE_RINGTONE, RingtoneManager.TYPE_NOTIFICATION)
            .firstNotNullOfOrNull { RingtoneManager.getActualDefaultRingtoneUri(context, it) }
            ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
        return try {
            MediaPlayer().apply {
                setAudioAttributes(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_ALARM)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                        .build(),
                )
                setDataSource(context, uri)
                isLooping = true
                prepare()
                start()
            }
        } catch (e: Exception) {
            Log.w(TAG, "cannot play the alarm sound", e)
            null
        }
    }

    private fun vibrator(context: Context): Vibrator? {
        val v = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            context.getSystemService(VibratorManager::class.java)?.defaultVibrator
        } else {
            @Suppress("DEPRECATION")
            context.getSystemService(Context.VIBRATOR_SERVICE) as? Vibrator
        }
        return v?.takeIf { it.hasVibrator() }
    }

    /** Vibrates as an alarm, so it also runs in silent mode. */
    private fun vibrate(vibrator: Vibrator?, effect: VibrationEffect) {
        vibrator ?: return
        if (Build.VERSION.SDK_INT >= 33) {
            vibrator.vibrate(effect, VibrationAttributes.createForUsage(VibrationAttributes.USAGE_ALARM))
        } else {
            @Suppress("DEPRECATION")
            vibrator.vibrate(effect, AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ALARM).build())
        }
    }

    /**
     * An active session with remote volume receives the volume keys when no window takes them,
     * including with the screen off and on the lock screen; any press stops the ring.
     */
    private fun volumeKeySession(context: Context): MediaSession {
        val session = MediaSession(context, "covey-ring")
        session.setPlaybackToRemote(object : VolumeProvider(VOLUME_CONTROL_RELATIVE, 100, 50) {
            override fun onAdjustVolume(direction: Int) = stop(context)
            override fun onSetVolumeTo(volume: Int) = stop(context)
        })
        session.setPlaybackState(
            PlaybackState.Builder()
                .setState(PlaybackState.STATE_PLAYING, 0, 1f)
                .setActions(PlaybackState.ACTION_STOP or PlaybackState.ACTION_PLAY_PAUSE)
                .build(),
        )
        session.setCallback(object : MediaSession.Callback() {
            override fun onMediaButtonEvent(mediaButtonIntent: Intent): Boolean {
                stop(context)
                return true
            }
        })
        session.isActive = true
        return session
    }

    private fun openApp(context: Context): PendingIntent = PendingIntent.getActivity(
        context, 3,
        Intent(context, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    private fun post(context: Context, n: Notification) {
        try {
            context.getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, n)
        } catch (_: SecurityException) {
            // Notifications not permitted; the sound and vibration still play.
        }
    }
}

/** The notification's Stop button and its dismissal. */
class DeviceRingReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == DeviceRing.ACTION_STOP) DeviceRing.stop(context)
    }
}

/**
 * The full-screen page a ring shows on the lock screen. Any key (volume, back, a keyboard's) or
 * the Stop button stops the ring.
 */
class RingActivity : Activity() {
    companion object {
        const val EXTRA_TITLE = "title"
        const val EXTRA_MESSAGE = "message"
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (Build.VERSION.SDK_INT >= 27) {
            setShowWhenLocked(true)
            setTurnScreenOn(true)
        }
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        val pad = (24 * resources.displayMetrics.density).toInt()
        val layout = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setPadding(pad, pad, pad, pad)
            setBackgroundColor(Color.BLACK)
        }
        layout.addView(TextView(this).apply {
            text = intent.getStringExtra(EXTRA_TITLE) ?: "A paired device is looking for this one"
            setTextColor(Color.WHITE)
            textSize = 24f
            setTypeface(typeface, Typeface.BOLD)
            gravity = Gravity.CENTER
        })
        intent.getStringExtra(EXTRA_MESSAGE)?.takeIf { it.isNotBlank() }?.let { msg ->
            layout.addView(TextView(this).apply {
                text = msg
                setTextColor(Color.LTGRAY)
                textSize = 18f
                gravity = Gravity.CENTER
                setPadding(0, pad, 0, 0)
            })
        }
        layout.addView(TextView(this).apply {
            text = "Press any button to stop"
            setTextColor(Color.GRAY)
            textSize = 14f
            gravity = Gravity.CENTER
            setPadding(0, pad, 0, pad)
        })
        layout.addView(Button(this).apply {
            text = "Stop"
            textSize = 20f
            setOnClickListener { DeviceRing.stop(this@RingActivity) }
        })
        setContentView(layout)
        DeviceRing.attach(this)
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent?): Boolean {
        DeviceRing.stop(this)
        finish()
        return true
    }
}
