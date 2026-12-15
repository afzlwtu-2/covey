// Unit tests for when Covey holds the CPU awake.
package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.nio.file.Files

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

    @Test
    fun lanTransferHoldsWhileBusyAndEndsAfterQuiet() {
        assertEquals("transfer", keepAwakeReason(relayAwake = false, offlineSetting = false, lanUp = true, internet = true, transfer = true))
        // No LAN link: the Wi-Fi locks would not help a relay or mobile transfer.
        assertEquals("", keepAwakeReason(relayAwake = false, offlineSetting = false, lanUp = false, internet = true, transfer = true))
        // Starts at the first busy sample.
        assertTrue(transferBusy(holding = false, bps = TRANSFER_START_BPS, now = 0, quietSince = 0))
        assertFalse(transferBusy(holding = false, bps = TRANSFER_START_BPS - 1, now = 0, quietSince = 0))
        // Slow but not quiet: keep holding (a transfer that slowed down).
        assertTrue(transferBusy(holding = true, bps = TRANSFER_STOP_BPS, now = 50_000, quietSince = 0))
        // Quiet for less than the hold time: keep; after it: release.
        assertTrue(transferBusy(holding = true, bps = 0, now = 15_000, quietSince = 10_000))
        assertFalse(transferBusy(holding = true, bps = 0, now = 10_000 + TRANSFER_HOLD_MS, quietSince = 10_000))
    }

    @Test
    fun backgroundServiceYieldsToDeepDozeOnlyWhenClosedIdleAndPushReady() {
        assertTrue(
            shouldYieldToDoze(
                uiVisible = false,
                pushWakeReady = true,
                hasInternet = true,
                hasTerminal = false,
                hasTransfer = false,
                hasProxy = false,
                hasDesktop = false,
                agentBusy = false,
                pushWakeGraceActive = false,
            )
        )
        // Each active workload or lack of FCM push/internet prevents yielding.
        assertFalse(shouldYieldToDoze(true, true, true, false, false, false, false, false, false))
        assertFalse(shouldYieldToDoze(false, false, true, false, false, false, false, false, false))
        assertFalse(shouldYieldToDoze(false, true, false, false, false, false, false, false, false))
        assertFalse(shouldYieldToDoze(false, true, true, true, false, false, false, false, false))
        assertFalse(shouldYieldToDoze(false, true, true, false, true, false, false, false, false))
        assertFalse(shouldYieldToDoze(false, true, true, false, false, true, false, false, false))
        assertFalse(shouldYieldToDoze(false, true, true, false, false, false, true, false, false))
        assertFalse(shouldYieldToDoze(false, true, true, false, false, false, false, true, false))
        assertFalse(shouldYieldToDoze(false, true, true, false, false, false, false, false, true))
    }

    @Test
    fun pushWakeReadyRequiresTokenAndRegisteredRelayPushConfig() {
        val dir = Files.createTempDirectory("covey-push-test").toFile()
        try {
            assertFalse(PushWake.isWakeReady(dir))
            File(dir, "push").mkdirs()
            File(dir, "push/token").writeText("fcm-token-1234567890")
            assertFalse(PushWake.isWakeReady(dir))
            File(dir, "relay-status.json").writeText(
                """{"push_registered":false,"push":{"project_id":"p","api_key":"k"}}"""
            )
            assertFalse(PushWake.isWakeReady(dir))
            File(dir, "relay-status.json").writeText(
                """{"push_registered":true,"push":{"project_id":"p","api_key":"k"}}"""
            )
            assertTrue(PushWake.isWakeReady(dir))
        } finally {
            dir.deleteRecursively()
        }
    }
}
