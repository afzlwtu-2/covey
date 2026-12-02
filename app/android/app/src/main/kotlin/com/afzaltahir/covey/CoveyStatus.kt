package com.afzaltahir.covey

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.os.Build

/**
 * One ongoing notification for every long-running Covey service: staying online for paired
 * devices, SSH and Tailscale, background Termux tabs, the SOCKS5 proxy and file transfers.
 *
 * Each service still runs as its own foreground service (so each keeps its own lifetime and
 * foreground-service type), but they all post the same notification ID. Android keeps a shared
 * notification while any foreground service still uses that ID; [leave] detaches it from the
 * stopping service and updates the text for the parts that remain. Remote desktop keeps its own
 * notification because Android expects a visible screen-capture indicator.
 */
object CoveyStatus {
    const val ID = 6
    const val CHANNEL = "background-online"

    const val ONLINE = "online"
    const val TERMINAL = "terminal"
    const val PROXY = "proxy"
    const val TRANSFER = "transfer"

    private val order = listOf(ONLINE, TERMINAL, PROXY, TRANSFER)
    private val active = linkedSetOf<String>()

    private fun ensureChannel(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL, "Covey online", NotificationManager.IMPORTANCE_MIN)
        )
        // Channels of the separate notifications this one replaces.
        for (old in listOf("terminal-workspace", "local-proxy", "transfers")) {
            runCatching { nm.deleteNotificationChannel(old) }
        }
    }

    /** The parts currently shown, in display order (for tests and diagnostics). */
    @Synchronized fun parts(): List<String> = order.filter { it in active }

    /** Title and text for [parts]; pure, so it can be unit-tested. */
    fun text(parts: Collection<String>): Pair<String, String> {
        val online = ONLINE in parts
        val items = mutableListOf<String>()
        if (online) items += listOf("paired devices", "SSH", "Tailscale")
        if (TERMINAL in parts) items += "Termux tabs"
        if (PROXY in parts) items += "SOCKS5 proxy"
        val title = when {
            TRANSFER in parts && items.isEmpty() -> "Covey transfer"
            online -> "Covey is online"
            TERMINAL in parts -> "Covey Termux"
            PROXY in parts -> "Covey SOCKS5"
            else -> "Covey"
        }
        val body = buildString {
            if (items.isNotEmpty()) {
                val list = if (items.size == 1) items[0]
                else items.dropLast(1).joinToString(", ") + " and " + items.last()
                append(list.replaceFirstChar { it.uppercase() })
                append(if (items.size == 1) " keeps running" else " stay running")
            }
            if (TRANSFER in parts) {
                if (isNotEmpty()) append(" · ")
                append("Transferring and verifying files")
            }
        }
        return title to body
    }

    @Synchronized
    fun build(context: Context): Notification {
        ensureChannel(context)
        val parts = order.filter { it in active }
        val (title, body) = text(parts)
        val open = PendingIntent.getActivity(
            context, 5, Intent(context, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE
        )
        val b = Notification.Builder(context, CHANNEL)
            .setContentTitle(title)
            .setContentText(body)
            .setStyle(Notification.BigTextStyle().bigText(body))
            .setSmallIcon(
                if (TRANSFER in parts) android.R.drawable.stat_sys_download
                else android.R.drawable.stat_sys_data_bluetooth
            )
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(open)
        fun action(label: String, cls: Class<*>, act: String, code: Int) = b.addAction(
            Notification.Action.Builder(
                null, label,
                PendingIntent.getService(context, code, Intent(context, cls).setAction(act), PendingIntent.FLAG_IMMUTABLE)
            ).build()
        )
        if (TRANSFER in parts) action("Cancel transfer", TransferService::class.java, "cancel", 2)
        if (TERMINAL in parts) action("Stop Termux", TerminalService::class.java, "stop", 0)
        if (PROXY in parts) action("Stop proxy", ProxyService::class.java, "stop", 1)
        if (ONLINE in parts && b.build().actions.orEmpty().size < 3) {
            action("Go offline", BackgroundService::class.java, "offline", 5)
        }
        return b.build()
    }

    /** Puts [service] in the foreground under the shared notification, showing [part]. */
    fun enter(service: Service, part: String, type: Int) {
        val added = synchronized(this) { active.add(part) }
        try {
            val n = build(service)
            if (Build.VERSION.SDK_INT >= 29 && type != 0) {
                service.startForeground(ID, n, type)
            } else {
                service.startForeground(ID, n)
            }
        } catch (error: Exception) {
            // Android refused the foreground start: do not advertise this part.
            if (added) synchronized(this) { active.remove(part) }
            throw error
        }
    }

    /**
     * Removes [part]. While other parts remain the notification stays (detached from [service])
     * with updated text; the last part removes it.
     */
    fun leave(service: Service, part: String) {
        val remaining = synchronized(this) {
            if (!active.remove(part)) return
            active.isNotEmpty()
        }
        if (remaining) {
            service.stopForeground(Service.STOP_FOREGROUND_DETACH)
            service.getSystemService(NotificationManager::class.java).notify(ID, build(service))
        } else {
            service.stopForeground(Service.STOP_FOREGROUND_REMOVE)
        }
    }
}
