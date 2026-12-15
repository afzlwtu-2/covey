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
    fun idleBackgroundServiceRequiresExplicitLanFallback() {
        // Closed, idle, FCM push wake ready, offline setting off -> NO BackgroundService (deep Doze).
        assertFalse(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = true,
                pushWakeReady = true,
                hasInternet = true,
                offlineSetting = false,
                agentBusy = false,
                pushWakeGraceActive = false,
            )
        )
        // Visible UI with FCM push ready -> MainActivity runs agent directly (no persistent notification).
        assertFalse(
            shouldKeepBackgroundService(
                uiVisible = true,
                enabled = true,
                pushWakeReady = true,
                hasInternet = true,
                offlineSetting = false,
                agentBusy = false,
                pushWakeGraceActive = false,
            )
        )
        // Offline without "Stay reachable offline" -> stays off.
        assertFalse(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = true,
                pushWakeReady = true,
                hasInternet = false,
                offlineSetting = false,
                agentBusy = false,
                pushWakeGraceActive = false,
            )
        )
        // Offline WITH "Stay reachable offline" -> stays on for offline LAN.
        assertTrue(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = true,
                pushWakeReady = true,
                hasInternet = false,
                offlineSetting = true,
                agentBusy = false,
                pushWakeGraceActive = false,
            )
        )
        // Closed with active agent chat / SSH -> stays on until work finishes.
        assertTrue(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = true,
                pushWakeReady = true,
                hasInternet = true,
                offlineSetting = false,
                agentBusy = true,
                pushWakeGraceActive = false,
            )
        )
        // Woken by FCM push -> stays on for push-wake grace window.
        assertTrue(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = true,
                pushWakeReady = true,
                hasInternet = true,
                offlineSetting = false,
                agentBusy = false,
                pushWakeGraceActive = true,
            )
        )
        // Without FCM, closing the app must still leave it idle unless LAN was enabled.
        assertFalse(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = true,
                pushWakeReady = false,
                hasInternet = true,
                offlineSetting = false,
                agentBusy = false,
                pushWakeGraceActive = false,
            )
        )
        assertTrue(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = true,
                pushWakeReady = false,
                hasInternet = true,
                offlineSetting = true,
                agentBusy = false,
                pushWakeGraceActive = false,
            )
        )
        // Disabled in settings -> never runs.
        assertFalse(
            shouldKeepBackgroundService(
                uiVisible = false,
                enabled = false,
                pushWakeReady = false,
                hasInternet = false,
                offlineSetting = true,
                agentBusy = true,
                pushWakeGraceActive = true,
            )
        )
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

    @Test
    fun lanCoordinatorDelaysStopOnlyForEnabledHiddenIdleProcess() {
        // Hidden while a live agent is running and enabled -> delay stop for handoff / browser switch.
        assertTrue(
            shouldDelayAgentStop(
                agentEnabled = true,
                visible = false,
                terminalActive = false,
                hasActiveProcess = true,
            )
        )
        // Explicitly disabled in Settings -> stop immediately without waiting.
        assertFalse(
            shouldDelayAgentStop(
                agentEnabled = false,
                visible = false,
                terminalActive = false,
                hasActiveProcess = true,
            )
        )
        // Visible UI or BackgroundService/terminal holder -> never stop.
        assertFalse(
            shouldDelayAgentStop(
                agentEnabled = true,
                visible = true,
                terminalActive = false,
                hasActiveProcess = true,
            )
        )
        assertFalse(
            shouldDelayAgentStop(
                agentEnabled = true,
                visible = false,
                terminalActive = true,
                hasActiveProcess = true,
            )
        )
        // No active process -> no delayed stop needed.
        assertFalse(
            shouldDelayAgentStop(
                agentEnabled = true,
                visible = false,
                terminalActive = false,
                hasActiveProcess = false,
            )
        )
    }
}
