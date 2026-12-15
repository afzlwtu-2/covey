package com.afzaltahir.covey

import android.annotation.SuppressLint
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import android.provider.Settings

/**
 * Pure decision helper for yielding [BackgroundService] to Android deep Doze:
 * when the UI is closed, internet is up, FCM push wake is registered with covey-relay,
 * and no terminal, transfer, proxy, remote desktop or active agent work is running,
 * Covey stops its foreground service and clears its persistent notification so Android
 * can put the app into deep Doze until opened or woken by a high-priority FCM push.
 */
internal fun shouldYieldToDoze(
    uiVisible: Boolean,
    pushWakeReady: Boolean,
    hasInternet: Boolean,
    hasTerminal: Boolean,
    hasTransfer: Boolean,
    hasProxy: Boolean,
    hasDesktop: Boolean,
    agentBusy: Boolean,
    pushWakeGraceActive: Boolean,
): Boolean =
    !uiVisible &&
        pushWakeReady &&
        hasInternet &&
        !hasTerminal &&
        !hasTransfer &&
        !hasProxy &&
        !hasDesktop &&
        !agentBusy &&
        !pushWakeGraceActive

/**
 * Keeps the agent, Agent SSH, app Tailscale (tsnet) and WireGuard online while the app
 * needs them in the background. When internet + covey-relay FCM push wake are ready and
 * no terminal, transfer, proxy, remote desktop or active agent work is running after the
 * UI closes, this service stops itself so the persistent notification disappears and
 * Android can enter deep Doze; paired devices wake it on demand via FCM.
 */
class BackgroundService : Service() {
    companion object {
        const val PREF = "stay_online_background"
        private const val HOLDER = "background"
        const val ACTION_PUSH_WAKE = "push_wake"
        const val ACTION_BOOT_SYNC = "boot_sync"
        private const val ACTION_OFFLINE = "offline"
        private const val IDLE_CLOSE_DELAY_MS = 5_000L
        private const val TASK_REMOVED_DELAY_MS = 1_500L
        private const val PUSH_WAKE_GRACE_MS = 60_000L
        private const val BOOT_SYNC_GRACE_MS = 20_000L

        private val main = Handler(Looper.getMainLooper())
        @Volatile private var uiVisible = false
        @Volatile private var agentBusy = false
        @Volatile private var pushWakeUntil = 0L
        @Volatile private var instance: BackgroundService? = null
        private var pendingIdleCheck: Runnable? = null

        fun enabled(context: Context): Boolean {
            val prefs = DeviceSettings.prefs(context)
            return prefs.getBoolean(PREF, true) && prefs.getBoolean("agent_enabled", true)
        }

        private fun hasValidatedInternet(context: Context): Boolean {
            if (KeepAwake.hasInternet()) return true
            val cm = context.applicationContext.getSystemService(ConnectivityManager::class.java) ?: return false
            return cm.getNetworkCapabilities(cm.activeNetwork)
                ?.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) == true
        }

        /** Called from MainActivity onResume/onStop/onDestroy. */
        fun onUiVisible(context: Context, visible: Boolean, immediate: Boolean = false) {
            uiVisible = visible
            val app = context.applicationContext
            if (visible) {
                cancelIdleCheck()
                sync(app)
            } else {
                scheduleIdleCheck(app, if (immediate) TASK_REMOVED_DELAY_MS else IDLE_CLOSE_DELAY_MS)
            }
        }

        /** Called when an FCM push wake arrives from covey-relay. */
        fun wakeForPush(context: Context) {
            val app = context.applicationContext
            pushWakeUntil = maxOf(pushWakeUntil, SystemClock.elapsedRealtime() + PUSH_WAKE_GRACE_MS)
            cancelIdleCheck()
            if (!enabled(app)) return
            try {
                app.startForegroundService(Intent(app, BackgroundService::class.java).setAction(ACTION_PUSH_WAKE))
            } catch (error: IllegalStateException) {
                android.util.Log.w("Covey.Online", "Android deferred push-wake service", error)
            }
        }

        /** Called from StartReceiver on boot or app update to refresh FCM/relay registration. */
        fun syncAfterBoot(context: Context) {
            val app = context.applicationContext
            if (!enabled(app)) return
            pushWakeUntil = maxOf(pushWakeUntil, SystemClock.elapsedRealtime() + BOOT_SYNC_GRACE_MS)
            try {
                app.startForegroundService(Intent(app, BackgroundService::class.java).setAction(ACTION_BOOT_SYNC))
            } catch (error: IllegalStateException) {
                android.util.Log.w("Covey.Online", "Android deferred boot service", error)
            }
        }

        /** Called when the agent reports busy state changes (peer connections, SSH, working chats). */
        fun onAgentBusy(context: Context, busy: Boolean) {
            agentBusy = busy
            if (busy) {
                cancelIdleCheck()
            } else if (!uiVisible) {
                scheduleIdleCheck(context.applicationContext, IDLE_CLOSE_DELAY_MS)
            }
        }

        /** Schedules an idle check so BackgroundService yields to deep Doze once work finishes. */
        fun scheduleIdleCheck(context: Context, delayMs: Long = IDLE_CLOSE_DELAY_MS) {
            val app = context.applicationContext
            main.post {
                cancelIdleCheck()
                if (uiVisible) return@post
                val now = SystemClock.elapsedRealtime()
                val graceLeft = (pushWakeUntil - now).coerceAtLeast(0L)
                val wait = maxOf(delayMs, graceLeft)
                val task = Runnable {
                    pendingIdleCheck = null
                    evaluateIdleYield(app)
                }
                pendingIdleCheck = task
                main.postDelayed(task, wait)
            }
        }

        private fun cancelIdleCheck() {
            pendingIdleCheck?.let { main.removeCallbacks(it) }
            pendingIdleCheck = null
        }

        private fun evaluateIdleYield(context: Context) {
            val svc = instance ?: return
            val parts = CoveyStatus.parts()
            val now = SystemClock.elapsedRealtime()
            val graceActive = now < pushWakeUntil
            val yieldNow = shouldYieldToDoze(
                uiVisible = uiVisible,
                pushWakeReady = PushWake.isWakeReady(context),
                hasInternet = hasValidatedInternet(context),
                hasTerminal = TerminalService.keepingWorkspace || CoveyStatus.TERMINAL in parts,
                hasTransfer = CoveyStatus.TRANSFER in parts || KeepAwake.isTransferBusy(),
                hasProxy = CoveyStatus.PROXY in parts,
                hasDesktop = DesktopHostService.running,
                agentBusy = agentBusy,
                pushWakeGraceActive = graceActive,
            )
            if (yieldNow) {
                android.util.Log.i("Covey.Online", "idle with FCM push wake ready: yielding foreground service for Android deep Doze")
                svc.stopSelf()
            } else if (!uiVisible && graceActive) {
                scheduleIdleCheck(context, (pushWakeUntil - now) + 500L)
            }
        }

        /** Starts or stops the service to match the setting. */
        fun sync(context: Context) {
            val intent = Intent(context, BackgroundService::class.java)
            if (enabled(context)) {
                val now = SystemClock.elapsedRealtime()
                val parts = CoveyStatus.parts()
                // Do not needlessly respawn the persistent notification while closed and idle with push wake ready.
                if (shouldYieldToDoze(
                        uiVisible = uiVisible,
                        pushWakeReady = PushWake.isWakeReady(context),
                        hasInternet = hasValidatedInternet(context),
                        hasTerminal = TerminalService.keepingWorkspace || CoveyStatus.TERMINAL in parts,
                        hasTransfer = CoveyStatus.TRANSFER in parts || KeepAwake.isTransferBusy(),
                        hasProxy = CoveyStatus.PROXY in parts,
                        hasDesktop = DesktopHostService.running,
                        agentBusy = agentBusy,
                        pushWakeGraceActive = now < pushWakeUntil,
                    )
                ) {
                    context.stopService(intent)
                    return
                }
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
        instance = this
        if (intent?.action == ACTION_OFFLINE) {
            DeviceSettings.prefs(this).edit().putBoolean(PREF, false).apply()
            stopSelf()
            return START_NOT_STICKY
        }
        if (!enabled(this)) {
            stopSelf()
            return START_NOT_STICKY
        }
        if (intent?.action == ACTION_PUSH_WAKE) {
            pushWakeUntil = maxOf(pushWakeUntil, SystemClock.elapsedRealtime() + PUSH_WAKE_GRACE_MS)
        } else if (intent?.action == ACTION_BOOT_SYNC) {
            pushWakeUntil = maxOf(pushWakeUntil, SystemClock.elapsedRealtime() + BOOT_SYNC_GRACE_MS)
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
        if (!uiVisible) {
            scheduleIdleCheck(applicationContext, IDLE_CLOSE_DELAY_MS)
        }
        return if (PushWake.isWakeReady(this)) START_NOT_STICKY else START_STICKY
    }

    override fun onTaskRemoved(rootIntent: Intent?) {
        super.onTaskRemoved(rootIntent)
        uiVisible = false
        scheduleIdleCheck(applicationContext, TASK_REMOVED_DELAY_MS)
    }

    override fun onDestroy() {
        if (instance === this) instance = null
        cancelIdleCheck()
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
