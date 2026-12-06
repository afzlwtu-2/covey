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

// A tether can be registered as a Wi-Fi network. Keep its existing binding policy
// when the tethering callback identifies its physical role.
internal fun isRegisteredWifiLink(link: Map<String, Any?>): Boolean =
    (link["kind"] == "wifi" || link["kind"] == "hotspot") &&
        !(link["network_handle"] as? String).isNullOrEmpty()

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
    fun watch(context: Context, onChanged: (Set<String>) -> Unit): AutoCloseable? {
        val manager = context.getSystemService(TetheringManager::class.java) ?: return null
        var listening = true
        val callback = object : TetheringManager.TetheringEventCallback {
            override fun onTetheredInterfacesChanged(interfaces: MutableSet<TetheringInterface>) {
                if (!listening) return
                onChanged(interfaces.filter { it.type == TetheringManager.TETHERING_WIFI }
                    .map { it.`interface` }.toSet())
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
