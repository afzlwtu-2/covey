package com.afzaltahir.covey

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper

/**
 * Foreground service that owns the screen capture while a paired device
 * views this phone. Android requires a mediaProjection foreground service
 * before the projection is obtained, and shows its notification throughout.
 */
class DesktopHostService : Service() {
    companion object {
        @Volatile var running = false
            private set
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        running = true
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel("remote-desktop", "Remote desktop", NotificationManager.IMPORTANCE_LOW))
        val stop = android.app.PendingIntent.getService(this, 0,
            Intent(this, DesktopHostService::class.java).setAction("stop"), android.app.PendingIntent.FLAG_IMMUTABLE)
        val notification = Notification.Builder(this, "remote-desktop")
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle("Sharing this screen")
            .setContentText("A paired device can see this screen.")
            .addAction(Notification.Action.Builder(null, "Stop", stop).build())
            .setOngoing(true)
            .build()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(41, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)
        } else {
            startForeground(41, notification)
        }
        if (intent?.action == "stop") {
            DesktopHost.projection.getAndSet(null)?.stop()
            stopSelf()
            return START_NOT_STICKY
        }
        val code = intent?.getIntExtra("code", 0) ?: 0
        @Suppress("DEPRECATION")
        val data: Intent? = intent?.getParcelableExtra("data")
        val mp = if (data != null) runCatching {
            getSystemService(MediaProjectionManager::class.java).getMediaProjection(code, data)
        }.getOrNull() else null
        if (mp == null) {
            DesktopHost.consentError = "Android did not start screen capture."
        } else {
            mp.registerCallback(object : MediaProjection.Callback() {
                override fun onStop() {
                    DesktopHost.projection.compareAndSet(mp, null)
                    stopSelf()
                }
            }, Handler(Looper.getMainLooper()))
            DesktopHost.projection.set(mp)
        }
        DesktopHost.consent?.countDown()
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        running = false
        DesktopHost.projection.getAndSet(null)?.stop()
        BackgroundService.scheduleIdleCheck(applicationContext, 2_000L)
        super.onDestroy()
    }
}
