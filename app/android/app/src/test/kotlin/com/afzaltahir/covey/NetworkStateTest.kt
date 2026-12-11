// Unit tests for the metered-network file the agent reads before updating agent CLIs.
package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Test

class NetworkStateTest {
    @Test
    fun unmeteredWifiIsFree() {
        assertEquals(
            """{"online":true,"metered":false,"wifi":true,"ethernet":false,"cellular":false,"at":5}""",
            meteredJson(online = true, notMetered = true, wifi = true, ethernet = false, cellular = false, at = 5),
        )
    }

    @Test
    fun mobileDataAndHotspotsAreMetered() {
        // Mobile data, and Wi-Fi the router (a phone hotspot) or the owner marked metered.
        assertEquals(
            """{"online":true,"metered":true,"wifi":false,"ethernet":false,"cellular":true,"at":1}""",
            meteredJson(online = true, notMetered = false, wifi = false, ethernet = false, cellular = true, at = 1),
        )
        assertEquals(
            """{"online":true,"metered":true,"wifi":true,"ethernet":false,"cellular":false,"at":1}""",
            meteredJson(online = true, notMetered = false, wifi = true, ethernet = false, cellular = false, at = 1),
        )
    }

    @Test
    fun offlineCountsAsMetered() {
        assertEquals(
            """{"online":false,"metered":true,"wifi":false,"ethernet":false,"cellular":false,"at":2}""",
            meteredJson(online = false, notMetered = true, wifi = false, ethernet = false, cellular = false, at = 2),
        )
    }
}
