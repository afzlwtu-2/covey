package com.afzaltahir.covey

import java.util.concurrent.Executors
import java.util.concurrent.ScheduledExecutorService
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit

/**
 * Holds Android's Wi-Fi multicast lock only while a core command is looking for peers.
 *
 * The core's mDNS search (`internal/discovery/mdns.go`, `Browse`) answers within 3 s, but a
 * command such as a file transfer can run for an hour. Holding the lock for the whole command
 * kept Wi-Fi delivering every multicast packet on the LAN, which woke the phone every few
 * seconds on busy office networks. [open] takes the lock for [windowMs]; opening again (for
 * example after the network changes and the core searches again) restarts the window.
 */
class MulticastWindow(
    private val acquire: () -> Unit,
    private val release: () -> Unit,
    private val windowMs: Long = DEFAULT_WINDOW_MS,
    private val scheduler: ScheduledExecutorService = sharedScheduler,
) {
    private var held = false
    private var closed = false
    private var pending: ScheduledFuture<*>? = null

    @Synchronized
    fun open() {
        if (closed) return
        pending?.cancel(false)
        if (!held) {
            acquire()
            held = true
        }
        pending = scheduler.schedule({ expire() }, windowMs, TimeUnit.MILLISECONDS)
    }

    @Synchronized
    fun close() {
        closed = true
        pending?.cancel(false)
        pending = null
        drop()
    }

    @Synchronized
    private fun expire() {
        pending = null
        drop()
    }

    private fun drop() {
        if (held) {
            held = false
            release()
        }
    }

    companion object {
        /** Startup plus the core's 3 s mDNS search, with room for a slow first answer. */
        const val DEFAULT_WINDOW_MS = 8_000L

        private val sharedScheduler: ScheduledExecutorService by lazy {
            Executors.newSingleThreadScheduledExecutor { r ->
                Thread(r, "covey-multicast-window").apply { isDaemon = true }
            }
        }
    }
}
