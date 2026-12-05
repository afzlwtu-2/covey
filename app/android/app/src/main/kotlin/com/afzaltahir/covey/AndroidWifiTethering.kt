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
): Map<String, Any?>? {
    val exact = options.firstOrNull { network ->
        val handle = network["network_handle"] as? String ?: ""
        handle == policyHandle &&
            network["cidr"] == policyCidr &&
            network["interface"] == policyInterface
    }
    if (exact != null || !allowWifiRoaming) return exact
    return defaultWifiNetwork(options, activeHandle)
}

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
