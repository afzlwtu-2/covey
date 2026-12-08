package com.afzaltahir.covey

// Shows alerts that paired devices send when a program needs input or finished (covey notify).

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.os.FileObserver
import org.json.JSONObject
import java.io.File

/**
 * The Covey agent writes each alert it receives as a JSON file into its private inbox
 * (STATE/alerts/inbox); this watcher posts it to the "Agent alerts" channel and removes the
 * file. A tap opens Covey on a terminal to the sending device. It is the same in the Root,
 * Shizuku and Standard tiers: app-private files and ordinary notifications only, and the
 * FileObserver sleeps until a file arrives, so it costs no wakeups.
 */
internal object AgentAlerts {
    const val CHANNEL = "agent-input"
    const val ACTION_OPEN = "com.afzaltahir.covey.OPEN_ALERT"
    const val EXTRA_ALERT = "alert"
    private var observer: FileObserver? = null

    @Synchronized
    fun start(context: Context) {
        if (observer != null) return
        val app = context.applicationContext
        val dir = File(CoreRuntime.stateDir(app), "alerts/inbox")
        if (!dir.isDirectory && !dir.mkdirs()) return
        try {
            android.system.Os.chmod(dir.parentFile!!.path, 448) // 0700
            android.system.Os.chmod(dir.path, 448)
        } catch (_: Exception) {}
        app.getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(CHANNEL, "Agent alerts", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "A program on a paired device needs your input or finished its work"
            },
        )
        @Suppress("DEPRECATION") // FileObserver(File) needs API 29; minSdk is 28.
        val watcher = object : FileObserver(dir.path, CLOSE_WRITE or MOVED_TO) {
            override fun onEvent(event: Int, path: String?) {
                if (path != null && path.endsWith(".json") && !path.startsWith(".")) post(app, File(dir, path))
            }
        }
        watcher.startWatching()
        observer = watcher
        // Alerts that arrived while nothing was watching.
        dir.listFiles { f -> f.name.endsWith(".json") && !f.name.startsWith(".") }
            ?.sortedBy { it.name }?.forEach { post(app, it) }
    }

    private fun post(context: Context, file: File) {
        val alert = try {
            JSONObject(file.readText())
        } catch (_: Exception) {
            file.delete()
            return
        }
        file.delete()
        var title = alert.optString("title").ifBlank { "A program needs you" }
        val from = alert.optString("from")
        if (from.isNotBlank()) title += " · $from"
        val where = listOf(alert.optString("tmux_session"), alert.optString("tmux_window"))
            .filter { it.isNotBlank() }.joinToString(":")
        val body = listOf(alert.optString("body"), if (where.isNotEmpty()) "tmux $where" else "")
            .filter { it.isNotBlank() }.joinToString("\n")
        // One notification per program: a newer alert from the same pane replaces the older one.
        val key = alert.optString("from_id") + "|" + alert.optString("tmux_pane").ifBlank { alert.optString("source") }
        val open = PendingIntent.getActivity(
            context, key.hashCode(),
            Intent(context, MainActivity::class.java)
                .setAction(ACTION_OPEN)
                .putExtra(EXTRA_ALERT, alert.toString())
                .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val builder = Notification.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle(title)
            .setStyle(Notification.BigTextStyle().bigText(body))
            .setCategory(Notification.CATEGORY_MESSAGE)
            .setContentIntent(open)
            .setAutoCancel(true)
        if (body.isNotBlank()) builder.setContentText(body)
        val at = alert.optLong("at")
        if (at > 0) builder.setWhen(at).setShowWhen(true)
        try {
            context.getSystemService(NotificationManager::class.java).notify(key.hashCode(), builder.build())
        } catch (_: SecurityException) {
            // Notifications not permitted; the alert stays in the Home inbox.
        }
    }
}
