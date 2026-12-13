package com.afzaltahir.covey

import android.annotation.TargetApi
import android.content.Context
import android.net.TetheringInterface
import android.net.TetheringManager

internal fun androidLanKind(iface: String, tetheredWifi: Set<String>, registeredWifi: Boolean = false): String? =
    when {
        iface in tetheredWifi || iface.startsWith("ap") || iface.startsWith("swlan") ||
            iface.startsWith("softap") -> "hotspot"
        registeredWifi || iface.startsWith("wlan") -> "wifi"
        iface.startsWith("p2p") -> "wifi_direct"
        iface.startsWith("rndis") || iface.startsWith("usb") || iface.startsWith("eth") -> "usb_net"
        else -> null
    }

/**
 * The links this phone hosts (its hotspot, USB, NCM, Bluetooth or Ethernet
 * tethering), in the order the agent serves them: Wi-Fi hotspots first.
 * `tethered` is what Android reports as tethered right now (the tethering
 * callback on Android 16+, the tether-state broadcast before), so no
 * interface name is assumed. Networks the phone joins are never in
 * `tethered`; [pickLanLink] serves them first. Peers still need pairing and
 * mutual TLS on every link.
 */
internal fun hostedLinks(options: List<Map<String, Any?>>, tethered: Set<String>): List<Map<String, Any?>> =
    options.filter { it["interface"] in tethered }
        .sortedBy { if (it["kind"] == "hotspot") 0 else 1 }

/**
 * Interfaces with a local address that no Android network owns: the scan in
 * `LanCoordinator.networks()` adds them with an empty handle. A network the phone joins is
 * always a registered Android network, so these are links it hosts (hotspot, USB tethering,
 * a Wi-Fi Direct group), also on phones that report no tethering to apps.
 */
internal fun unjoinedLocalInterfaces(options: List<Map<String, Any?>>): Set<String> =
    options.filter { (it["network_handle"] as? String).isNullOrEmpty() }
        .mapNotNull { it["interface"] as? String }.toSet()

/** Active tethered interfaces from Android's sticky tether-state broadcast. */
internal fun tetheredFromBroadcast(intent: android.content.Intent?): Set<String> =
    intent?.getStringArrayListExtra("tetherArray")?.filter { it.isNotBlank() }?.toSet() ?: emptySet()

// A tether can be registered as a Wi-Fi network. Keep its existing binding policy
// when the tethering callback identifies its physical role.
internal fun isRegisteredWifiLink(link: Map<String, Any?>): Boolean =
    (link["kind"] == "wifi" || link["kind"] == "hotspot") &&
        !(link["network_handle"] as? String).isNullOrEmpty()

/**
 * Whether a helper process should bind itself to the selected network. A
 * local-only network, such as this phone's own hotspot on Android 16, has no
 * internet: a process bound to it cannot reach a relay, Tailscale or DNS.
 * Android already routes the hotspot's subnet to it for unbound sockets, so
 * the process stays unbound there and keeps the default network for the rest.
 */
internal fun bindsProcessToNetwork(hasInternet: Boolean, localOnly: Boolean): Boolean =
    hasInternet || !localOnly

/** The handle to pass as COVEY_NETWORK_HANDLE, or null to leave the process unbound. */
internal fun processNetworkHandle(cm: android.net.ConnectivityManager?, handle: String?): String? {
    if (handle.isNullOrEmpty()) return null
    if (cm == null || android.os.Build.VERSION.SDK_INT < 35) return handle
    val network = cm.allNetworks.firstOrNull { it.networkHandle.toString() == handle } ?: return handle
    val caps = cm.getNetworkCapabilities(network) ?: return handle
    val internet = caps.hasCapability(android.net.NetworkCapabilities.NET_CAPABILITY_INTERNET)
    val localOnly = caps.hasCapability(android.net.NetworkCapabilities.NET_CAPABILITY_LOCAL_NETWORK)
    return handle.takeIf { bindsProcessToNetwork(internet, localOnly) }
}

internal fun defaultWifiNetwork(options: List<Map<String, Any?>>, activeHandle: String?): Map<String, Any?>? {
    val candidates = options.filter(::isRegisteredWifiLink)
    return candidates.firstOrNull { it["network_handle"] == activeHandle }
        ?: candidates.singleOrNull()
}

/** Networks this phone joined (Wi-Fi, Ethernet, USB to a computer), the active one first. */
internal fun joinedLinks(options: List<Map<String, Any?>>, tethered: Set<String>, activeHandle: String?): List<Map<String, Any?>> =
    options.filter { it["interface"] !in tethered && (it["kind"] == "wifi" || it["kind"] == "usb_net") }
        .sortedBy {
            when {
                activeHandle != null && it["network_handle"] == activeHandle -> 0
                it["kind"] == "wifi" -> 1
                else -> 2
            }
        }

/**
 * The link the agent listens on. Every link is usable, so nothing waits for
 * the user: the link the app chose (a direct link, or one picked in Links)
 * while it is up, else the default Wi-Fi, else any other network this phone
 * joined, else a link it hosts.
 */
internal fun pickLanLink(
    chosen: Map<String, Any?>?,
    options: List<Map<String, Any?>>,
    tethered: Set<String>,
    activeHandle: String?,
): Map<String, Any?>? =
    chosen ?: defaultWifiNetwork(options, activeHandle)
        ?: joinedLinks(options, tethered, activeHandle).firstOrNull()
        ?: hostedLinks(options, tethered).firstOrNull()

internal fun matchWifiPolicy(
    policyHandle: String,
    policyCidr: String,
    policyInterface: String,
    options: List<Map<String, Any?>>,
    activeHandle: String?,
    policySsid: String = "",
    policyKind: String = "",
): Map<String, Any?>? {
    val exact = options.firstOrNull { network ->
        val handle = network["network_handle"] as? String ?: ""
        handle == policyHandle &&
            network["cidr"] == policyCidr &&
            network["interface"] == policyInterface
    }
    if (exact != null) return exact
    // Rejoining the chosen Wi-Fi (a phone's hotspot that was turned off and on,
    // or a router after a drop) gives Android a new network handle and often a
    // new address. The same network name keeps the choice.
    if (policySsid.isBlank() || policyKind != "wifi") return null
    val same = options.filter {
        it["kind"] == "wifi" && isRegisteredWifiLink(it) && it["ssid"] == policySsid
    }
    return same.firstOrNull { it["network_handle"] == activeHandle } ?: same.singleOrNull()
}

/** The Wi-Fi network name without Android's quotes; null when Android withholds it. */
internal fun cleanWifiSsid(raw: String?): String? =
    raw?.removeSurrounding("\"")?.takeIf { it.isNotBlank() && it != "<unknown ssid>" }

@TargetApi(36)
internal object AndroidWifiTethering {
    /** Reports the Wi-Fi tether interfaces and every tethered interface. */
    fun watch(context: Context, onChanged: (Set<String>, Set<String>) -> Unit): AutoCloseable? {
        val manager = context.getSystemService(TetheringManager::class.java) ?: return null
        var listening = true
        val callback = object : TetheringManager.TetheringEventCallback {
            override fun onTetheredInterfacesChanged(interfaces: MutableSet<TetheringInterface>) {
                if (!listening) return
                onChanged(
                    interfaces.filter { it.type == TetheringManager.TETHERING_WIFI }.map { it.`interface` }.toSet(),
                    interfaces.map { it.`interface` }.toSet(),
                )
            }
        }
        return try {
            manager.registerTetheringEventCallback(context.mainExecutor, callback)
            AutoCloseable {
                listening = false
                manager.unregisterTetheringEventCallback(callback)
            }
        } catch (_: SecurityException) {
            null
        }
    }
}
