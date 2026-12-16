package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Test

class MulticastWindowTest {
    private var acquired = 0
    private var released = 0
    private fun window(ms: Long) = MulticastWindow({ acquired++ }, { released++ }, ms)

    @Test
    fun releasesTheLockWhenTheWindowEndsAlthoughTheCommandStillRuns() {
        val w = window(50)
        w.open()
        assertEquals(1, acquired)
        Thread.sleep(300)
        assertEquals("a long transfer must not keep the lock", 1, released)
        w.close()
        assertEquals("closing after expiry releases nothing twice", 1, released)
    }

    @Test
    fun reopeningExtendsTheWindowWithoutAcquiringTwice() {
        val w = window(200)
        w.open()
        Thread.sleep(120)
        w.open()
        Thread.sleep(120)
        assertEquals(1, acquired)
        assertEquals("the second open restarted the window", 0, released)
        Thread.sleep(250)
        assertEquals(1, released)
        w.close()
    }

    @Test
    fun reopensAfterExpiryForANewNetwork() {
        val w = window(50)
        w.open()
        Thread.sleep(200)
        w.open()
        assertEquals(2, acquired)
        w.close()
        assertEquals(2, released)
    }

    @Test
    fun closeReleasesAtOnceAndBlocksLateOpens() {
        val w = window(10_000)
        w.open()
        w.close()
        assertEquals(1, released)
        w.open()
        assertEquals("a network callback after the command ended must not take the lock", 1, acquired)
        Thread.sleep(50)
        assertEquals(1, released)
    }
}
