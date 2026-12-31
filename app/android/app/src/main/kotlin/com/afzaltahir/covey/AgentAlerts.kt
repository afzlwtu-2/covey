package com.afzaltahir.covey

// Shows agent alerts from subscribed devices, with buttons for the agent's choices and an inline reply that answer into its pane.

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
 * file. A tap opens Covey on a terminal to the sending device, or on the chat for an agent
 * chat's alert. Each chat keeps one notification; a "clear" alert takes it down once the chat
 * was answered anywhere. It is the same in the Root,
 * Shizuku and Standard tiers: app-private files and ordinary notifications only, and the
 * FileObserver sleeps until a file arrives, so it costs no wakeups.
 */
internal object AgentAlerts {
    /** Alerts that need the owner or report a finished chat, with Covey's chime. */
    const val CHANNEL = "agent-chime"
    /** The earlier channel with the system's default sound, removed in favour of [CHANNEL]. */
    const val OLD_CHANNEL_ID = "agent-input"
    /** A looping chat stopped by itself: its tone repeats until the notification is seen. */
    const val CHANNEL_ATTENTION = "agent-attention"
    const val ACTION_OPEN = "com.afzaltahir.covey.OPEN_ALERT"
    const val EXTRA_ALERT = "alert"
    private var observer: FileObserver? = null

    /** The notification categories, only while something can post them. */
    fun channels(app: Context) {
        if (AddonEntries.notifies(app)) {
            ensureAlertChannel(app)
            ensureAttentionChannel(app)
        } else {
            val nm = app.getSystemService(android.app.NotificationManager::class.java)
            for (id in listOf(CHANNEL, CHANNEL_ATTENTION)) nm.deleteNotificationChannel(id)
        }
    }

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
        channels(app)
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
        val chat = alert.optString("chat")
        // One notification per program: a newer alert from the same pane or chat replaces the older one.
        val key = alert.optString("from_id") + "|" +
            if (chat.isNotBlank()) "chat:$chat" else alert.optString("tmux_pane").ifBlank { alert.optString("source") }
        if (alert.optString("kind") == "clear") {
            // The chat was answered or continued somewhere: its question is no longer open.
            context.getSystemService(NotificationManager::class.java).cancel(key.hashCode())
            return
        }
        var title = alert.optString("title").ifBlank { "A program needs you" }
        val from = alert.optString("from")
        if (from.isNotBlank()) title += " · $from"
        val where = listOf(alert.optString("tmux_session"), alert.optString("tmux_window"))
            .filter { it.isNotBlank() }.joinToString(":")
        val body = listOf(alert.optString("body"), if (where.isNotEmpty()) "tmux $where" else "")
            .filter { it.isNotBlank() }.joinToString("\n")
        val open = PendingIntent.getActivity(
            context, key.hashCode(),
            Intent(context, MainActivity::class.java)
                .setAction(ACTION_OPEN)
                .putExtra(EXTRA_ALERT, alert.toString())
                .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val attention = alert.optString("kind") == "attention"
        val builder = Notification.Builder(context, if (attention) CHANNEL_ATTENTION else CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle(title)
            .setStyle(Notification.BigTextStyle().bigText(body))
            .setCategory(Notification.CATEGORY_MESSAGE)
            .setContentIntent(open)
            .setAutoCancel(true)
        if (body.isNotBlank()) builder.setContentText(body)
        val at = alert.optLong("at")
        if (at > 0) builder.setWhen(at).setShowWhen(true)
        val peer = alert.optString("from_id")
        val agent = alert.optString("agent")
        // A chat on this device has no sender: its answer goes to the local chat API.
        val localChat = peer.isBlank() && agent.startsWith("chat:")
        if ((peer.isNotBlank() || localChat) && agent.isNotBlank()) {
            val options = alert.optJSONArray("options")
            val choices = (0 until (options?.length() ?: 0)).mapNotNull { i ->
                options?.optJSONObject(i)?.let { it.optString("key") to it.optString("label") }
            }.filter { it.first.isNotBlank() && it.second.isNotBlank() }
            val prompt = alert.optString("prompt")
            if (prompt.isNotBlank()) builder.setSubText(prompt)
            val id = key.hashCode()
            val alertId = alert.optString("id")
            builder.addExtras(android.os.Bundle().apply { putString(AgentAnswerReceiver.EXTRA_ALERT_ID, alertId) })
            // A finished or failed chat takes its next message from the notification.
            val finished = alert.optString("kind") in setOf("done", "failed") && agent.startsWith("chat:") && ":" !in agent.removePrefix("chat:")
            answerActions(choices, if (finished) "Continue" else "Reply").forEachIndexed { index, action ->
                builder.addAction(AgentAnswerReceiver.action(context, id, index, peer, agent, alertId, title, action))
            }
        }
        if (attention) builder.setCategory(Notification.CATEGORY_REMINDER)
        try {
            val n = builder.build()
            // The tone repeats until the notification is opened or dismissed.
            if (attention) n.flags = n.flags or Notification.FLAG_INSISTENT
            context.getSystemService(NotificationManager::class.java).notify(key.hashCode(), n)
        } catch (_: SecurityException) {
            // Notifications not permitted; the alert stays in the Home inbox.
        }
    }
}

/**
 * The "Agent alerts" channel: Covey's chime (res/raw/covey_chime.wav, the same tone Linux
 * desktops play) and a short vibration, following the ringer and Do Not Disturb.
 */
internal fun ensureAlertChannel(context: Context) {
    val nm = context.getSystemService(NotificationManager::class.java)
    if (nm.getNotificationChannel(AgentAlerts.CHANNEL) == null) {
        nm.createNotificationChannel(
            NotificationChannel(AgentAlerts.CHANNEL, "Agent alerts", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "A program on a paired device needs your input or finished its work"
                setSound(
                    android.net.Uri.parse("android.resource://${context.packageName}/${R.raw.covey_chime}"),
                    android.media.AudioAttributes.Builder()
                        .setUsage(android.media.AudioAttributes.USAGE_NOTIFICATION)
                        .setContentType(android.media.AudioAttributes.CONTENT_TYPE_SONIFICATION)
                        .build(),
                )
                enableVibration(true)
                vibrationPattern = longArrayOf(0, 120, 80, 120)
            },
        )
    }
    nm.deleteNotificationChannel(AgentAlerts.OLD_CHANNEL_ID)
}

/**
 * The "Agent loop needs you" channel: the alarm tone (the owner picks another in the channel's
 * settings, opened from a chat's Loop sheet), following the ringer and Do Not Disturb.
 */
internal fun ensureAttentionChannel(context: Context) {
    val nm = context.getSystemService(NotificationManager::class.java)
    if (nm.getNotificationChannel(AgentAlerts.CHANNEL_ATTENTION) != null) return
    nm.createNotificationChannel(
        NotificationChannel(AgentAlerts.CHANNEL_ATTENTION, "Agent loop needs you", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "A looping agent chat stopped by itself (nothing left to do, or errors kept coming). The tone repeats until you look."
            setSound(
                android.media.RingtoneManager.getDefaultUri(android.media.RingtoneManager.TYPE_ALARM),
                android.media.AudioAttributes.Builder()
                    .setUsage(android.media.AudioAttributes.USAGE_NOTIFICATION_EVENT)
                    .setContentType(android.media.AudioAttributes.CONTENT_TYPE_SONIFICATION)
                    .build(),
            )
            enableVibration(true)
        },
    )
}

/** Opens the "Agent loop needs you" channel's settings, where the owner picks its tone. */
internal fun openAttentionToneSettings(context: Context) {
    ensureAttentionChannel(context)
    context.startActivity(
        Intent(android.provider.Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
            .putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, context.packageName)
            .putExtra(android.provider.Settings.EXTRA_CHANNEL_ID, AgentAlerts.CHANNEL_ATTENTION)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
    )
}

/** One button on an agent alert: a numbered choice, or the inline reply when [option] is empty. */
internal data class AnswerAction(val option: String, val label: String)

/**
 * The buttons an alert gets. Android shows three: up to two choices and a reply, or the first
 * three choices when there are more (the last choice usually leads to a typed answer anyway).
 */
internal fun answerActions(choices: List<Pair<String, String>>, reply: String = "Reply"): List<AnswerAction> {
    val buttons = choices.map { (key, label) ->
        AnswerAction(key, "$key. ${label.take(24).trimEnd()}${if (label.length > 24) "…" else ""}")
    }
    return if (buttons.size >= 3) buttons.take(3) else buttons + AnswerAction("", reply)
}
