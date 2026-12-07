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

/** Android's own USB (RNDIS) and NCM tether interfaces: `rndis0`, `ncm0`, `usb0`. */
internal fun isUsbTetherInterface(iface: String): Boolean =
    Regex("^(rndis|ncm|usb)\\d+$").matches(iface)

/**
 * The USB tether this phone hosts for a computer, when no approved Wi-Fi is up.
 * The cable reaches only that computer, as this phone's own hotspot reaches only
 * its clients, so the agent listens there without a separate approval; peers
 * still need pairing and mutual TLS. A USB network this phone joins (Waydroid's
 * `eth0`, a USB Ethernet adapter) is a registered Android network with a handle
 * and still needs **Use for Direct TCP**.
 */
internal fun hostedUsbTether(options: List<Map<String, Any?>>, tetheredUsb: Set<String>): Map<String, Any?>? =
    options.firstOrNull { link ->
        val iface = link["interface"] as? String ?: ""
        link["kind"] == "usb_net" &&
            (link["network_handle"] as? String).isNullOrEmpty() &&
            (iface in tetheredUsb || isUsbTetherInterface(iface))
    }

// A tether can be registered as a Wi-Fi network. Keep its existing binding policy
// when the tethering callback identifies its physical role.
internal fun isRegisteredWifiLink(link: Map<String, Any?>): Boolean =
    (link["kind"] == "wifi" || link["kind"] == "hotspot") &&
        !(link["network_handle"] as? String).isNullOrEmpty()

/**
 * Whether a helper process should bind itself to an approved network. A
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

internal fun matchWifiPolicy(
    policyHandle: String,
    policyCidr: String,
    policyInterface: String,
    allowWifiRoaming: Boolean,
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
    if (allowWifiRoaming) return defaultWifiNetwork(options, activeHandle)
    // Rejoining the approved Wi-Fi (a phone's hotspot that was turned off and on,
    // or a router after a drop) gives Android a new network handle and often a
    // new address. The same network name keeps that approval; other Wi-Fi does not.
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
    // TetheringManager.TETHERING_USB, TETHERING_NCM and TETHERING_ETHERNET are
    // system APIs; their values are fixed in AOSP.
    private val USB_TETHER_TYPES = setOf(1, 4, 5)

    /** Reports the Wi-Fi tether interfaces and the USB/NCM/Ethernet tether interfaces. */
    fun watch(context: Context, onChanged: (Set<String>, Set<String>) -> Unit): AutoCloseable? {
        val manager = context.getSystemService(TetheringManager::class.java) ?: return null
        var listening = true
        val callback = object : TetheringManager.TetheringEventCallback {
            override fun onTetheredInterfacesChanged(interfaces: MutableSet<TetheringInterface>) {
                if (!listening) return
                onChanged(
                    interfaces.filter { it.type == TetheringManager.TETHERING_WIFI }.map { it.`interface` }.toSet(),
                    interfaces.filter { it.type in USB_TETHER_TYPES }.map { it.`interface` }.toSet(),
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
