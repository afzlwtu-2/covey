package com.afzaltahir.covey

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Brings the agent back after the phone restarts or Covey is updated. Without it a phone
 * stayed unreachable (files, SSH, remote desktop, alerts) until someone opened Covey.
 * Android lets a receiver of these broadcasts start a foreground service; the service
 * itself honours "Stay online in the background" and the agent switch.
 */
class StartReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            Intent.ACTION_BOOT_COMPLETED, Intent.ACTION_MY_PACKAGE_REPLACED -> {
                if (BackgroundService.enabled(context)) BackgroundService.syncAfterBoot(context)
                // Settings → Local ADB: adbd back on 127.0.0.1:5555 for Termux's adb.
                SelfAdb.ensureAsync(context)
            }
        }
    }
}
