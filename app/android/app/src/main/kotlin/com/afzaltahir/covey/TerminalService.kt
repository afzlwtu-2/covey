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
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.SystemClock
import java.io.File
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/** Keeps Android from reclaiming the app while the user has live tmux tabs. */
class TerminalService : Service() {
    companion object {
        @Volatile var keepingWorkspace = false
            private set

        fun keepWorkspace(context: Context) {
            try {
                context.startForegroundService(Intent(context, TerminalService::class.java))
            } catch (error: IllegalStateException) {
                android.util.Log.w("Covey.Terminal", "Could not start background Terminal", error)
            }
        }
    }

    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()
    private var startupDeadline = 0L
    private var generation = 0
    private val checkWorkspace: Runnable = object : Runnable {
        override fun run() {
            val owner = generation
            worker.execute {
                val running = runWorkspaceCommand("running")
                main.post {
                    if (owner != generation) return@post
                    if (running || SystemClock.elapsedRealtime() < startupDeadline) {
                        main.postDelayed(this, 8_000L)
                    } else {
                        stopSelf()
                    }
                }
            }
        }
    }

    private fun runWorkspaceCommand(action: String): Boolean = runCatching {
        val binary = GoBinaryManager.resolve(this, "core")
        val state = File(filesDir, "covey")
        val sink = File("/dev/null")
        val process = ProcessBuilder(binary.path, "--state", state.path, "terminal-workspace", action)
            .redirectOutput(sink).redirectErrorStream(true).start()
        try {
            process.waitFor(4, TimeUnit.SECONDS) && process.exitValue() == 0
        } finally {
            if (process.isAlive) process.destroyForcibly()
        }
    }.getOrDefault(false)

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val owner = ++generation
        main.removeCallbacks(checkWorkspace)
        if (intent?.action == "stop") {
            worker.execute {
                runWorkspaceCommand("stop")
                main.post { if (owner == generation) stopSelf(startId) }
            }
            return START_NOT_STICKY
        }

        CoveyStatus.enter(this, CoveyStatus.TERMINAL, if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0)
        if (!keepingWorkspace) {
            keepingWorkspace = true
            AndroidAgent.get(this).keepAlive("terminal", true)
        }
        startupDeadline = SystemClock.elapsedRealtime() + 20_000L
        main.postDelayed(checkWorkspace, 4_000L)
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        generation++
        main.removeCallbacks(checkWorkspace)
        worker.shutdownNow()
        if (keepingWorkspace) {
            keepingWorkspace = false
            AndroidAgent.get(this).keepAlive("terminal", false)
        }
        CoveyStatus.leave(this, CoveyStatus.TERMINAL)
        BackgroundService.scheduleIdleCheck(applicationContext, 2_000L)
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null
}
