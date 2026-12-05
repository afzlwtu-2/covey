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
}
