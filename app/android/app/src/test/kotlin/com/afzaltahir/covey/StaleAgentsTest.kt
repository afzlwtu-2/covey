package com.afzaltahir.covey

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Unit tests for orphaned Covey agent detection in [StaleAgents]. */
class StaleAgentsTest {
    @Test
    fun matchesOwnMainAgentCommandLines() {
        assertTrue(
            StaleAgents.isOwnMainAgentArgs(
                listOf(
                    "/data/app/~~abc/com.termux-xyz/lib/arm64/libcovey_core.so",
                    "agent",
                    "--defer-migrations",
                    "--state",
                    "/data/user/0/com.termux/files/covey",
                    "--follow-android-network",
                    "--port",
                    "0",
                    "--loopback-port",
                    "8731",
                ),
            ),
        )
        assertTrue(
            StaleAgents.isOwnMainAgentArgs(
                listOf("/data/user/0/com.termux/files/covey/bin/core_42.bin", "agent", "--loopback-port", "8731"),
            ),
        )
    }

    @Test
    fun ignoresDirectListenersAndNonAgentCommands() {
        assertFalse(
            StaleAgents.isOwnMainAgentArgs(
                listOf(
                    "/data/app/~~abc/com.termux-xyz/lib/arm64/libcovey_core.so",
                    "agent",
                    "--interface",
                    "wlan1",
                    "--lan-cidr",
                    "192.168.43.0/24",
                    "--port",
                    "8731",
                ),
            ),
        )
        assertFalse(
            StaleAgents.isOwnMainAgentArgs(
                listOf("/data/app/~~abc/com.termux-xyz/lib/arm64/libcovey_core.so", "status"),
            ),
        )
        assertFalse(
            StaleAgents.isOwnMainAgentArgs(
                listOf("/system/bin/sh", "agent", "--follow-android-network"),
            ),
        )
    }
}
