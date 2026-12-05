package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class AndroidWifiTetheringTest {
    @Test
    fun tetheringIdentifiesVivoHotspotEvenWhenConnectivityReportsWifi() {
        val tethered = setOf("wlan2")
        assertEquals("hotspot", androidLanKind("wlan2", tethered, registeredWifi = true))
        assertEquals("hotspot", androidLanKind("wlan2", tethered))
        assertEquals("wifi", androidLanKind("wlan0", tethered, registeredWifi = true))
        assertEquals("wifi", androidLanKind("wlan2", emptySet(), registeredWifi = true))
    }

    @Test
    fun conventionalInterfacesRemainRecognizableWithoutTetheringEvents() {
        assertEquals("hotspot", androidLanKind("ap0", emptySet()))
        assertEquals("hotspot", androidLanKind("softap0", emptySet()))
        assertEquals("wifi_direct", androidLanKind("p2p0", emptySet()))
        assertEquals("usb_net", androidLanKind("rndis0", emptySet()))
        assertNull(androidLanKind("rmnet_data0", emptySet()))
    }

    @Test
    fun hotspotClientWifiIsEligibleWithoutMeteredHandling() {
        val hotspotClientWifi = mapOf(
            "interface" to "wlan0",
            "cidr" to "10.157.130.116/24",
            "network_handle" to "4200",
            "kind" to "wifi",
        )
        assertEquals(hotspotClientWifi, defaultWifiNetwork(listOf(hotspotClientWifi), activeHandle = "4200"))
        assertEquals(
            hotspotClientWifi,
            matchWifiPolicy(
                policyHandle = "4200",
                policyCidr = "10.157.130.116/24",
                policyInterface = "wlan0",
                allowWifiRoaming = false,
                options = listOf(hotspotClientWifi),
                activeHandle = "4200",
            ),
        )
        assertEquals(
            hotspotClientWifi,
            matchWifiPolicy(
                policyHandle = "9999",
                policyCidr = "192.168.1.20/24",
                policyInterface = "wlan0",
                allowWifiRoaming = true,
                options = listOf(hotspotClientWifi),
                activeHandle = "4200",
            ),
        )
    }
}
