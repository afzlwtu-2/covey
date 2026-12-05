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
