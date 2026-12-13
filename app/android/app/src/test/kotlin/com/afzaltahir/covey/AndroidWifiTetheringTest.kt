package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.assertFalse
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
    fun hotspotClientWifiIsUsedLikeAnyWifi() {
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
                options = listOf(hotspotClientWifi),
                activeHandle = "4200",
            ),
        )
        // A choice saved for another network falls back to the Wi-Fi in use.
        val stale = matchWifiPolicy(
            policyHandle = "9999",
            policyCidr = "192.168.1.20/24",
            policyInterface = "wlan0",
            options = listOf(hotspotClientWifi),
            activeHandle = "4200",
        )
        assertNull(stale)
        assertEquals(hotspotClientWifi, pickLanLink(stale, listOf(hotspotClientWifi), emptySet(), "4200"))
    }

    @Test
    fun everyLinkIsUsedWithoutAsking() {
        val waydroidEth = mapOf("interface" to "eth0", "cidr" to "192.168.233.3/24", "network_handle" to "100", "kind" to "usb_net")
        val wifi = mapOf("interface" to "wlan0", "cidr" to "192.168.1.5/24", "network_handle" to "9", "kind" to "wifi")
        val otherWifi = wifi + mapOf("network_handle" to "10", "cidr" to "10.1.1.5/24")
        val hotspot = mapOf("interface" to "ap0", "cidr" to "10.83.179.201/24", "network_handle" to "", "kind" to "hotspot")
        // Waydroid's Ethernet alone: served at once.
        assertEquals(waydroidEth, pickLanLink(null, listOf(waydroidEth), emptySet(), "100"))
        // The active Wi-Fi wins over Ethernet; with two Wi-Fi networks and neither active, one is still picked.
        assertEquals(wifi, pickLanLink(null, listOf(waydroidEth, wifi), emptySet(), "9"))
        assertEquals(wifi, pickLanLink(null, listOf(waydroidEth, wifi, otherWifi), emptySet(), null))
        // Only a hosted link: the agent serves it.
        assertEquals(hotspot, pickLanLink(null, listOf(hotspot), setOf("ap0"), null))
        // A chosen link stays chosen.
        assertEquals(otherWifi, pickLanLink(otherWifi, listOf(wifi, otherWifi), emptySet(), "9"))
        assertNull(pickLanLink(null, emptyList(), emptySet(), null))
    }

    @Test
    fun rejoinedWifiKeepsTheChoiceByName() {
        val rejoined = mapOf(
            "interface" to "wlan0",
            "cidr" to "10.44.12.30/24",
            "network_handle" to "5100",
            "kind" to "wifi",
            "ssid" to "hrm-v50",
        )
        val otherWifi = rejoined + mapOf("network_handle" to "5200", "cidr" to "192.168.1.9/24", "ssid" to "cafe")
        fun match(ssid: String, kind: String = "wifi", options: List<Map<String, Any?>>) = matchWifiPolicy(
            policyHandle = "4200",
            policyCidr = "10.157.130.116/24",
            policyInterface = "wlan0",
            options = options,
            activeHandle = "5100",
            policySsid = ssid,
            policyKind = kind,
        )
        assertEquals(rejoined, match("hrm-v50", options = listOf(rejoined)))
        assertNull(match("hrm-v50", options = listOf(otherWifi)))
        // Without a remembered name, or for a direct link, only the exact network matches.
        assertNull(match("", options = listOf(rejoined)))
        assertNull(match("hrm-v50", kind = "wifi_direct", options = listOf(rejoined)))
        assertEquals("hrm-v50", cleanWifiSsid("\"hrm-v50\""))
        assertNull(cleanWifiSsid("<unknown ssid>"))
    }

    @Test
    fun ownHotspotLeavesTheAgentOnTheInternet() {
        // This phone's own hotspot on Android 16 is local-only: binding to it
        // would cut the relay, Tailscale and DNS off.
        assertEquals(false, bindsProcessToNetwork(hasInternet = false, localOnly = true))
        // Ordinary Wi-Fi, and a joined group Android routes only when bound, stay bound.
        assertEquals(true, bindsProcessToNetwork(hasInternet = true, localOnly = false))
        assertEquals(true, bindsProcessToNetwork(hasInternet = false, localOnly = false))
        assertNull(processNetworkHandle(null, ""))
        assertEquals("42", processNetworkHandle(null, "42"))
    }

    @Test
    fun hostedLinksComeFromAndroidsTetheringReportNotInterfaceNames() {
        val usb = mapOf("interface" to "rndis0", "cidr" to "172.22.215.30/24", "network_handle" to "", "kind" to "usb_net")
        // The POCO's own hotspot is a registered local-only Wi-Fi network with a handle.
        val hotspot = mapOf("interface" to "ap0", "cidr" to "10.83.179.201/24", "network_handle" to "1163046866957", "kind" to "hotspot")
        val vivoHotspot = mapOf("interface" to "wlan2", "cidr" to "10.157.130.186/24", "network_handle" to "77", "kind" to "hotspot")
        val oddName = mapOf("interface" to "bt-pan", "cidr" to "192.168.44.1/24", "network_handle" to "", "kind" to "tether")
        val joinedWifi = mapOf("interface" to "wlan0", "cidr" to "192.168.1.5/24", "network_handle" to "9", "kind" to "wifi")
        val waydroidEth = mapOf("interface" to "eth0", "cidr" to "192.168.233.3/24", "network_handle" to "", "kind" to "usb_net")
        val all = listOf(joinedWifi, waydroidEth, usb, hotspot, vivoHotspot, oddName)
        // Hotspots first, whatever the interface is called.
        assertEquals(listOf(hotspot, usb), hostedLinks(all, setOf("rndis0", "ap0")))
        assertEquals(listOf(vivoHotspot), hostedLinks(all, setOf("wlan2")))
        assertEquals(listOf(oddName), hostedLinks(all, setOf("bt-pan")))
        // Nothing tethered: joined networks (Wi-Fi, Waydroid's eth0) are not hosted links; pickLanLink serves them.
        assertEquals(emptyList<Map<String, Any?>>(), hostedLinks(all, emptySet()))
    }

    @Test
    fun agentRestartBackoffGrowsToOneMinute() {
        var delay = LanCoordinator.RESTART_MIN_MS
        val seen = mutableListOf<Long>()
        repeat(7) { seen += delay; delay = LanCoordinator.nextRestartDelay(delay) }
        assertEquals(listOf(3_000L, 6_000L, 12_000L, 24_000L, 48_000L, 60_000L, 60_000L), seen)
    }

    @Test
    fun orphanRecoveryRecognisesHotSwappedCores() {
        assertTrue(LanCoordinator.isCoveyCoreBinaryName("libcovey_core.so"))
        assertTrue(LanCoordinator.isCoveyCoreBinaryName("core_1796677738890.bin"))
        assertFalse(LanCoordinator.isCoveyCoreBinaryName("sync_1796677738890.bin"))
        assertFalse(LanCoordinator.isCoveyCoreBinaryName("sh"))
    }

    // The Vivo V50 (Android 16, no root) hosts its hotspot on wlan2 and reports no tethering
    // to apps: the scan finds wlan2 with no Android network, and that alone makes it hosted.
    @Test
    fun unreportedHotspotIsFoundByTheScan() {
        val wlan2 = mapOf("interface" to "wlan2", "cidr" to "10.157.130.186/24", "network_handle" to "", "kind" to "hotspot")
        val hosted = unjoinedLocalInterfaces(listOf(wlan2))
        assertEquals(setOf("wlan2"), hosted)
        assertEquals(wlan2, pickLanLink(null, listOf(wlan2), hosted, activeHandle = null))
        assertEquals(listOf(wlan2), hostedLinks(listOf(wlan2), hosted))
        assertTrue(joinedLinks(listOf(wlan2), hosted, activeHandle = null).isEmpty())
        // A joined Wi-Fi keeps priority, and the hotspot is the second hosted link.
        val joined = mapOf("interface" to "wlan0", "cidr" to "192.168.1.20/24", "network_handle" to "77", "kind" to "wifi")
        val both = listOf(joined, wlan2)
        assertEquals(setOf("wlan2"), unjoinedLocalInterfaces(both))
        assertEquals(joined, pickLanLink(null, both, unjoinedLocalInterfaces(both), activeHandle = "77"))
    }
}
