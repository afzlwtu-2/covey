package com.afzaltahir.covey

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
 * Shows agent alerts forwarded by paired devices ("Claude needs your approval", "Codex
 * finished"). The Covey agent writes each alert as a JSON file into its private inbox; this
 * watcher posts it to the "Agent alerts" channel and removes the file. Works the same in the
 * Root, Shizuku and Standard tiers (app-private files and normal notifications only).
 */
internal object AgentAlerts {
    private const val CHANNEL = "agent-alerts"
    private var observer: FileObserver? = null

    @Synchronized
    fun start(context: Context) {
        if (observer != null) return
        val app = context.applicationContext
        val dir = File(app.filesDir, "devicebridge/notify/inbox")
        dir.mkdirs()
        app.getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(CHANNEL, "Agent alerts", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "Questions, approvals and finished work from agents on your devices"
            },
        )
        @Suppress("DEPRECATION") // FileObserver(File) needs API 29; minSdk is 28.
        val watcher = object : FileObserver(dir.path, CLOSE_WRITE or MOVED_TO) {
            override fun onEvent(event: Int, path: String?) {
                if (path != null && path.endsWith(".json")) post(app, File(dir, path))
            }
        }
        watcher.startWatching()
        observer = watcher
        // Alerts that arrived while nothing was watching.
        dir.listFiles { f -> f.name.endsWith(".json") }?.sortedBy { it.name }?.forEach { post(app, it) }
    }

    private fun post(context: Context, file: File) {
        val alert = try {
            JSONObject(file.readText())
        } catch (_: Exception) {
            file.delete()
            return
        }
        file.delete()
        var title = alert.optString("title").ifBlank { "Agent alert" }
        val from = alert.optString("from")
        if (from.isNotBlank()) title += " · $from"
        val body = alert.optString("body")
        val open = PendingIntent.getActivity(
            context, 7,
            Intent(context, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_IMMUTABLE,
        )
        val icon = when (alert.optString("kind")) {
            "approval", "question" -> android.R.drawable.ic_dialog_alert
            "failed" -> android.R.drawable.stat_notify_error
            else -> android.R.drawable.ic_dialog_info
        }
        val notification = Notification.Builder(context, CHANNEL)
            .setSmallIcon(icon)
            .setContentTitle(title)
            .setContentText(body)
            .setStyle(Notification.BigTextStyle().bigText(body))
            .setCategory(Notification.CATEGORY_MESSAGE)
            .setContentIntent(open)
            .setAutoCancel(true)
            .build()
        try {
            context.getSystemService(NotificationManager::class.java)
                .notify(file.name.hashCode(), notification)
        } catch (_: SecurityException) {
            // Notifications not permitted; the alert is dropped rather than retried forever.
        }
    }
}
