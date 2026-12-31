// What Android itself lists for Covey (share sheet, Accessibility, notification categories) follows the add-ons that are on.
package com.afzaltahir.covey

import android.content.ComponentName
import android.content.Context
import android.content.pm.PackageManager

internal object AddonEntries {
    /** Called when the app starts and when an add-on goes on or off. */
    fun apply(context: Context) {
        val app = context.applicationContext
        entry(app, "ShareTarget", DeviceSettings.hasAddon(app, "share"))
        val desktop = DeviceSettings.hasAddon(app, "desktop")
        entry(app, "DesktopAccessibilityService", desktop)
        if (desktop) DesktopHost.startIfEnabled(app) else DesktopHost.stop()
        DeviceRing.channels(app)
        AgentAlerts.channels(app)
    }

    /** Paired devices and agents ring, notify and ask for approvals here only with one of these. */
    fun notifies(context: Context): Boolean =
        listOf("actions", "agents", "mcp").any { DeviceSettings.hasAddon(context, it) }

    private fun entry(context: Context, name: String, on: Boolean) {
        val component = ComponentName(context.packageName, "${MainActivity::class.java.`package`!!.name}.$name")
        val wanted = if (on) PackageManager.COMPONENT_ENABLED_STATE_DEFAULT else PackageManager.COMPONENT_ENABLED_STATE_DISABLED
        runCatching {
            if (context.packageManager.getComponentEnabledSetting(component) != wanted) {
                context.packageManager.setComponentEnabledSetting(component, wanted, PackageManager.DONT_KILL_APP)
            }
        }.onFailure { android.util.Log.w("Covey.Addons", "Android refused the entry $name", it) }
    }
}
