package dev.devicebridge.devicebridge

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
            val prefs = context.getSharedPreferences("devicebridge-settings", Context.MODE_PRIVATE)
            return prefs.getBoolean(PREF, true) && prefs.getBoolean("agent_enabled", true)
        }

        /** Starts or stops the service to match the setting. */
        fun sync(context: Context) {
            val intent = Intent(context, BackgroundService::class.java)
            if (enabled(context)) {
                try {
                    context.startForegroundService(intent)
                } catch (error: IllegalStateException) {
                    android.util.Log.w("DeviceBridge.Online", "Android deferred the background service", error)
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
            getSharedPreferences("devicebridge-settings", MODE_PRIVATE).edit().putBoolean(PREF, false).apply()
            stopSelf()
            return START_NOT_STICKY
        }
        if (!enabled(this)) {
            stopSelf()
            return START_NOT_STICKY
        }
        val channel = "background-online"
        getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(channel, "DeviceBridge online", NotificationManager.IMPORTANCE_MIN)
        )
        val open = PendingIntent.getActivity(this, 5, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val offline = PendingIntent.getService(
            this, 5, Intent(this, BackgroundService::class.java).setAction("offline"), PendingIntent.FLAG_IMMUTABLE
        )
        val notification = Notification.Builder(this, channel)
            .setContentTitle("DeviceBridge is online")
            .setContentText("Paired devices, SSH and Tailscale stay reachable")
            .setSmallIcon(android.R.drawable.stat_sys_data_bluetooth)
            .setOngoing(true)
            .setContentIntent(open)
            .addAction(Notification.Action.Builder(null, "Go offline", offline).build())
            .build()
        try {
            if (Build.VERSION.SDK_INT >= 34) {
                startForeground(6, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
            } else {
                startForeground(6, notification)
            }
        } catch (error: Exception) {
            // A background restart can be refused unless the app is exempt
            // from battery optimization; the next app launch starts it again.
            android.util.Log.w("DeviceBridge.Online", "Android refused the background service", error)
            stopSelf()
            return START_NOT_STICKY
        }
        if (!holding) {
            holding = true
            AndroidAgent.get(this).keepAlive(HOLDER, true)
        }
        return START_STICKY
    }

    override fun onDestroy() {
        if (holding) {
            holding = false
            AndroidAgent.get(this).keepAlive(HOLDER, false)
        }
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null
}
