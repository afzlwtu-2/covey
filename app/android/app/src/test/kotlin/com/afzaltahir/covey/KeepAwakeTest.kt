// Unit tests for when Covey holds the CPU awake.
package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Test

class KeepAwakeTest {
    @Test
    fun wakeOnDemandHoldsWhileTheAgentIsAwake() {
        assertEquals("wake", keepAwakeReason(relayAwake = true, offlineSetting = false, lanUp = false, internet = true))
        assertEquals("", keepAwakeReason(relayAwake = false, offlineSetting = false, lanUp = true, internet = false))
    }

    @Test
    fun offlineSettingHoldsOnlyForALanWithoutInternet() {
        assertEquals("offline", keepAwakeReason(relayAwake = false, offlineSetting = true, lanUp = true, internet = false))
        // With internet a push can wake the phone, so it dozes.
        assertEquals("", keepAwakeReason(relayAwake = false, offlineSetting = true, lanUp = true, internet = true))
        // No link to serve: nothing to stay awake for.
        assertEquals("", keepAwakeReason(relayAwake = false, offlineSetting = true, lanUp = false, internet = false))
    }
}
