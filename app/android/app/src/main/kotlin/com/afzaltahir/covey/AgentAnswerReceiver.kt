package com.afzaltahir.covey

// Sends an answer from an agent alert's button or inline reply to the device that sent it.

import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.RemoteInput
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import org.json.JSONObject
import kotlin.concurrent.thread

/**
 * Runs `covey-core agents answer PEER -` (direct route first, then covey-relay), or for an agent
 * chat on this device `covey-core chat post /v1/chat/alert-answer -`, and replaces
 * the alert with what happened. The other device checks that this one still has its
 * "Terminal and commands" grant before typing anything. Standard, Shizuku and Root behave the
 * same: an app-private process and an ordinary notification.
 */
class AgentAnswerReceiver : BroadcastReceiver() {
    companion object {
        private const val ACTION = "com.afzaltahir.covey.AGENT_ANSWER"
        private const val REPLY = "reply"
        /** Which alert a notification shows, so an answer's result never covers a newer alert. */
        internal const val EXTRA_ALERT_ID = "covey_alert_id"

        internal fun action(
            context: Context,
            notification: Int,
            index: Int,
            peer: String,
            agent: String,
            alertId: String,
            title: String,
            answer: AnswerAction,
        ): Notification.Action {
            val intent = Intent(context, AgentAnswerReceiver::class.java)
                .setAction(ACTION)
                .putExtra("notification", notification)
                .putExtra("peer", peer)
                .putExtra("agent", agent)
                .putExtra("alert", alertId)
                .putExtra("title", title)
                .putExtra("option", answer.option)
                .putExtra("label", answer.label)
            val reply = answer.option.isEmpty()
            // A reply action's intent must be mutable so the system can add the typed text.
            val flags = PendingIntent.FLAG_UPDATE_CURRENT or
                if (reply) PendingIntent.FLAG_MUTABLE else PendingIntent.FLAG_IMMUTABLE
            val pending = PendingIntent.getBroadcast(context, notification * 8 + index, intent, flags)
            val builder = Notification.Action.Builder(null, answer.label, pending)
            if (reply) builder.addRemoteInput(RemoteInput.Builder(REPLY).setLabel(if (answer.label == "Continue") "Next message" else "Answer").build())
            return builder.build()
        }
    }

    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != ACTION) return
        val peer = intent.getStringExtra("peer").orEmpty()
        val agent = intent.getStringExtra("agent").orEmpty()
        val option = intent.getStringExtra("option").orEmpty()
        val text = RemoteInput.getResultsFromIntent(intent)?.getCharSequence(REPLY)?.toString()?.trim().orEmpty()
        val localChat = peer.isBlank() && agent.startsWith("chat:")
        if ((peer.isBlank() && !localChat) || agent.isBlank() || (option.isEmpty() && text.isEmpty())) return
        val notification = intent.getIntExtra("notification", 0)
        val title = intent.getStringExtra("title").orEmpty()
        val alertId = intent.getStringExtra("alert").orEmpty()
        val sent = if (option.isNotEmpty()) intent.getStringExtra("label").orEmpty() else text
        val app = context.applicationContext
        show(app, notification, alertId, title, "Sending “$sent”…", done = false)
        val pending = goAsync()
        thread(name = "covey-agent-answer") {
            try {
                val answer = JSONObject().put("agent", agent)
                if (option.isNotEmpty()) answer.put("option", option) else answer.put("text", text)
                val state = CoreRuntime.stateDir(app).path
                val args = if (localChat) {
                    // An agent chat on this device: its own chat API answers it.
                    listOf("--state", state, "chat", "post", "/v1/chat/alert-answer", "-")
                } else {
                    listOf("--state", state, "agents", "answer", peer, "-")
                }
                CoreRuntime.execute(app, args, answer.toString(), parallelProbe = true)
                show(app, notification, alertId, title, "Sent “$sent”", done = true)
            } catch (e: Exception) {
                val reason = e.message?.lineSequence()?.lastOrNull { it.isNotBlank() } ?: "unknown error"
                show(app, notification, alertId, title, "Not sent: $reason", done = true)
            } finally {
                pending.finish()
            }
        }
    }

    private fun show(context: Context, id: Int, alertId: String, title: String, text: String, done: Boolean) {
        val manager = context.getSystemService(NotificationManager::class.java)
        // The agent may already have asked something new (it reuses this notification); leave it.
        val shown = manager.activeNotifications.firstOrNull { it.id == id }
            ?.notification?.extras?.getString(EXTRA_ALERT_ID)
        if (shown != null && shown != alertId) return
        val open = PendingIntent.getActivity(
            context, id,
            Intent(context, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        ensureAlertChannel(context)
        val builder = Notification.Builder(context, AgentAlerts.CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle(title)
            .setContentText(text)
            .setContentIntent(open)
            .setOnlyAlertOnce(true)
            .setAutoCancel(true)
            .addExtras(android.os.Bundle().apply { putString(EXTRA_ALERT_ID, alertId) })
        if (done && text.startsWith("Sent")) builder.setTimeoutAfter(6_000)
        try {
            manager.notify(id, builder.build())
        } catch (_: SecurityException) {
        }
    }
}
