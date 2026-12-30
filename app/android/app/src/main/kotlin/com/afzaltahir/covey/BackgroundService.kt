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
 * Pure decision helper for whether [BackgroundService] (and its persistent "Covey is online"
 * notification) should run right now.
 *
 * When internet + covey-relay FCM push wake are ready:
 * - While the UI is open, MainActivity itself runs the agent and LAN listener with no
 *   persistent foreground notification.
 * - When the UI closes and no terminal/transfer/proxy/desktop/active agent work is running
 *   (and "Stay reachable offline" isn't holding an offline LAN), Covey runs NO foreground
 *   service so Android puts the app into deep Doze; paired devices wake it via FCM push.
 * - Terminal tabs, file transfers, SOCKS5 proxy and remote desktop each own their own
 *   foreground service and notification while active.
 */
internal fun shouldKeepBackgroundService(
    uiVisible: Boolean,
    enabled: Boolean,
    pushWakeReady: Boolean,
    hasInternet: Boolean,
    offlineSetting: Boolean,
    agentBusy: Boolean,
    pushWakeGraceActive: Boolean,
): Boolean {
    if (!enabled) return false
    if (pushWakeGraceActive) return true
    if (!uiVisible && agentBusy) return true
    return !uiVisible && offlineSetting && (!hasInternet || !pushWakeReady)
}

/**
 * Keeps the agent, Agent SSH, app Tailscale (tsnet) and WireGuard online when needed in the
 * background (active peer work / chats while closed, brief FCM push-wake handling, offline LAN
 * when "Stay reachable offline" is enabled and push is unavailable). When closed and
 * idle without that fallback, the service stops so Android can enter deep Doze.
 */
class BackgroundService : Service() {
    companion object {
        const val PREF = "stay_online_background"
        private const val HOLDER = "background"
        const val ACTION_PUSH_WAKE = "push_wake"
        const val ACTION_BOOT_SYNC = "boot_sync"
        private const val ACTION_OFFLINE = "offline"
        private const val IDLE_CLOSE_DELAY_MS = 2_000L
        private const val TASK_REMOVED_DELAY_MS = 1_000L
        private const val PUSH_WAKE_GRACE_MS = 25_000L
        private const val PUSH_WAKE_AFTER_CONNECT_MS = 15_000L
        private const val BOOT_SYNC_GRACE_MS = 12_000L

        private val main = Handler(Looper.getMainLooper())
        @Volatile private var uiVisible = false
        @Volatile private var agentBusy = false
        @Volatile private var pushWakeUntil = 0L
        @Volatile private var instance: BackgroundService? = null

        /**
         * Ends the running service. Never use Context.stopService for it: Android closes the whole
         * app when a service it was asked to start in the foreground is stopped before it exists.
         * A start that is still on its way checks shouldRunNow itself and ends on its own.
         */
        fun end() {
            instance?.let { it.stopSelf(it.lastStart) }
        }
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

        private fun shouldRunNow(context: Context): Boolean {
            val now = SystemClock.elapsedRealtime()
            return shouldKeepBackgroundService(
                uiVisible = uiVisible,
                enabled = enabled(context),
                pushWakeReady = PushWake.isWakeReady(context),
                hasInternet = hasValidatedInternet(context),
                offlineSetting = KeepAwake.enabled(context),
                agentBusy = agentBusy,
                pushWakeGraceActive = now < pushWakeUntil,
            )
        }

        /** Called from MainActivity onResume/onStop/onDestroy. */
        fun onUiVisible(context: Context, visible: Boolean, immediate: Boolean = false) {
            uiVisible = visible
            val app = context.applicationContext
            if (visible) {
                // Once the user opens the app, no push-wake grace is needed; MainActivity holds
                // the agent directly while visible, so clear any unneeded background notification.
                pushWakeUntil = 0L
                cancelIdleCheck()
                sync(app)
            } else {
                if (shouldRunNow(app)) {
                    sync(app)
                }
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

        /** Called when the relay connects after a push wake so idle devices return to deep Doze promptly. */
        fun onRelayConnected(context: Context) {
            val app = context.applicationContext
            val now = SystemClock.elapsedRealtime()
            val soon = now + PUSH_WAKE_AFTER_CONNECT_MS
            if (pushWakeUntil > soon) {
                pushWakeUntil = soon
                if (!uiVisible) scheduleIdleCheck(app, PUSH_WAKE_AFTER_CONNECT_MS)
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
            val app = context.applicationContext
            if (busy) {
                cancelIdleCheck()
                if (!uiVisible && enabled(app)) sync(app)
            } else if (!uiVisible) {
                scheduleIdleCheck(app, IDLE_CLOSE_DELAY_MS)
            }
        }

        /** Schedules an idle check so BackgroundService yields to deep Doze once work finishes. */
        fun scheduleIdleCheck(context: Context, delayMs: Long = IDLE_CLOSE_DELAY_MS) {
            val app = context.applicationContext
            main.post {
                cancelIdleCheck()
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
            if (instance == null) return
            val now = SystemClock.elapsedRealtime()
            val graceActive = now < pushWakeUntil
            if (!shouldRunNow(context)) {
                android.util.Log.i("Covey.Online", "idle with FCM push wake ready: yielding foreground service for Android deep Doze")
                end()
            } else if (!uiVisible && graceActive) {
                scheduleIdleCheck(context, (pushWakeUntil - now) + 500L)
            }
        }

        /** Starts or stops the service to match current state and settings. */
        fun sync(context: Context) {
            val intent = Intent(context, BackgroundService::class.java)
            if (shouldRunNow(context)) {
                try {
                    context.startForegroundService(intent)
                } catch (error: IllegalStateException) {
                    android.util.Log.w("Covey.Online", "Android deferred the background service", error)
                }
            } else {
                end()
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
    private var lastStart = 0

    override fun onCreate() {
        super.onCreate()
        // Satisfy Android's startForegroundService() contract even if stopService() races
        // before onStartCommand() runs (prevents ForegroundServiceDidNotStartInTimeException).
        runCatching {
            CoveyStatus.enter(
                this,
                CoveyStatus.ONLINE,
                if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0,
            )
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        instance = this
        lastStart = startId
        if (intent?.action == ACTION_OFFLINE) {
            DeviceSettings.prefs(this).edit().putBoolean(PREF, false).apply()
            runCatching { CoveyStatus.enter(this, CoveyStatus.ONLINE, if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0) }
            stopSelf(startId)
            return START_NOT_STICKY
        }
        if (intent?.action == ACTION_PUSH_WAKE) {
            pushWakeUntil = maxOf(pushWakeUntil, SystemClock.elapsedRealtime() + PUSH_WAKE_GRACE_MS)
        } else if (intent?.action == ACTION_BOOT_SYNC) {
            pushWakeUntil = maxOf(pushWakeUntil, SystemClock.elapsedRealtime() + BOOT_SYNC_GRACE_MS)
        }
        if (!shouldRunNow(this)) {
            // If Android started us via startForegroundService just as state flipped idle,
            // satisfy the foreground contract briefly before stopping so Android 12+ never throws.
            runCatching { CoveyStatus.enter(this, CoveyStatus.ONLINE, if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0) }
            stopSelf(startId)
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
            stopSelf(startId)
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
        val stickyOffline = KeepAwake.enabled(this) &&
            (!hasValidatedInternet(this) || !PushWake.isWakeReady(this))
        return if (stickyOffline) START_STICKY else START_NOT_STICKY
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
