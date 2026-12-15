package com.afzaltahir.covey

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder

/** Foreground lifetime for user-started file transfers. */
class TransferService : Service() {
    override fun onCreate() {
        super.onCreate()
        CoveyStatus.enter(this, CoveyStatus.TRANSFER, if (Build.VERSION.SDK_INT >= 29) ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC else 0)
    }
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == "cancel") CoreRuntime.cancel()
        return START_NOT_STICKY
    }
    override fun onTimeout(startId: Int, fgsType: Int) { CoreRuntime.cancel(); stopSelf() }
    override fun onDestroy() {
        CoveyStatus.leave(this, CoveyStatus.TRANSFER)
        BackgroundService.scheduleIdleCheck(applicationContext, 2_000L)
        super.onDestroy()
    }
    override fun onBind(intent: Intent?): IBinder? = null
}
