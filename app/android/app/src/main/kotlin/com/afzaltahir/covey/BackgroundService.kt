package com.afzaltahir.covey

import android.annotation.SuppressLint
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.Uri
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.provider.Settings

/**
 * Keeps the agent, Agent SSH, app Tailscale (tsnet) and WireGuard online
 * while the app is in the background or removed from Recents. Android keeps
 * a process with a foreground service; `stopWithTask="false"` keeps it when
 * the task is swiped away, and START_STICKY restarts it if Android stops it.
 */
class BackgroundService : Service() {
    companion object {
        const val PREF = "stay_online_background"
        private const val HOLDER = "background"

        fun enabled(context: Context): Boolean {
            val prefs = context.getSharedPreferences("covey-settings", Context.MODE_PRIVATE)
            return prefs.getBoolean(PREF, true) && prefs.getBoolean("agent_enabled", true)
        }

        /** Starts or stops the service to match the setting. */
        fun sync(context: Context) {
            val intent = Intent(context, BackgroundService::class.java)
            if (enabled(context)) {
                try {
                    context.startForegroundService(intent)
                } catch (error: IllegalStateException) {
                    android.util.Log.w("Covey.Online", "Android deferred the background service", error)
                }
            } else {
                context.stopService(intent)
            }
        }

        fun ignoringBatteryOptimizations(context: Context): Boolean =
            context.getSystemService(PowerManager::class.java)
                ?.isIgnoringBatteryOptimizations(context.packageName) == true

        /** Opens Android's own exemption dialog. No Root or Shizuku is needed. */
        @SuppressLint("BatteryLife")
        fun requestBatteryExemption(context: Context): Boolean {
            if (ignoringBatteryOptimizations(context)) return true
            val intent = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:${context.packageName}"))
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            return try {
                context.startActivity(intent)
                false
            } catch (_: Exception) {
                context.startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                false
            }
        }
    }

    private var holding = false

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == "offline") {
            getSharedPreferences("covey-settings", MODE_PRIVATE).edit().putBoolean(PREF, false).apply()
            stopSelf()
            return START_NOT_STICKY
        }
        if (!enabled(this)) {
            stopSelf()
            return START_NOT_STICKY
        }
        CoreRuntime.stateDir(this)
        AgentAlerts.start(this)
        NetworkState.start(this)
        DeviceRing.start(this)
        ShellUserServer.start(this)
        DesktopHost.startIfEnabled(applicationContext)
        try {
            CoveyStatus.enter(this, CoveyStatus.ONLINE, if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0)
        } catch (error: Exception) {
            // A background restart can be refused unless the app is exempt
            // from battery optimization; the next app launch starts it again.
            android.util.Log.w("Covey.Online", "Android refused the background service", error)
            stopSelf()
            return START_NOT_STICKY
        }
        if (!holding) {
            holding = true
            AndroidAgent.get(this).keepAlive(HOLDER, true)
        }
        AndroidAgent.get(this).lan.activateIfNeeded()
        KeepAwake.start(this)
        PushWake.refresh(this)
        return START_STICKY
    }

    override fun onDestroy() {
        KeepAwake.stop(this)
        if (holding) {
            holding = false
            AndroidAgent.get(this).keepAlive(HOLDER, false)
        }
        CoveyStatus.leave(this, CoveyStatus.ONLINE)
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null
}
