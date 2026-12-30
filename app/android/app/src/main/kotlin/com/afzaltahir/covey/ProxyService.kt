package com.afzaltahir.covey

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder

/** The screen and proxy service share one node, socket and Tailscale identity. */
internal object AndroidTailnet {
    private var node: TailnetCoordinator? = null
    var screenChanged: (() -> Unit)? = null

    fun coordinator(context: Context): TailnetCoordinator {
        return node ?: TailnetCoordinator(context.applicationContext) {
            CoreRuntime.refreshPullNetwork()
            screenChanged?.invoke()
        }.also { node = it }
    }

    fun syncProxy(context: Context, coordinator: TailnetCoordinator, config: Map<String, Any>) {
        val intent = Intent(context, ProxyService::class.java)
        if (coordinator.enabled() && config["socks5_enabled"] == true) {
            try {
                context.startForegroundService(intent)
            } catch (e: IllegalStateException) {
                android.util.Log.w("Covey.Proxy", "Android deferred background proxy start", e)
            }
        } else {
            ProxyService.end()
        }
    }
}

/** Preserves the user-enabled localhost proxy while other apps are visible. */
class ProxyService : Service() {
    companion object {
        @Volatile private var instance: ProxyService? = null

        /** A start still on its way checks the setting and ends itself (see BackgroundService.end). */
        fun end() {
            instance?.let { it.stopSelf(it.lastStart) }
        }
    }

    private lateinit var node: TailnetCoordinator
    private var lastStart = 0

    override fun onCreate() {
        super.onCreate()
        node = AndroidTailnet.coordinator(this)
    }

    private fun showForegroundNotification() =
        CoveyStatus.enter(this, CoveyStatus.PROXY, if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0)

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        instance = this
        lastStart = startId
        if (intent?.action != "stop") showForegroundNotification()
        val prefs = DeviceSettings.prefs(this)
        if (intent?.action == "stop") {
            prefs.edit().putBoolean("tsnet_socks5_enabled", false).apply()
            node.disableProxy()
        }
        if (!node.enabled() || !prefs.getBoolean("tsnet_socks5_enabled", false)) {
            stopSelf(startId)
            return START_NOT_STICKY
        }
        node.proxyServiceActive(true)
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        if (instance === this) instance = null
        node.proxyServiceActive(false)
        CoveyStatus.leave(this, CoveyStatus.PROXY)
        BackgroundService.scheduleIdleCheck(applicationContext, 2_000L)
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null
}
