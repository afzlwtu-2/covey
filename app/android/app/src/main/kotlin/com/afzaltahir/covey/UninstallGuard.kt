/** Protect from uninstall: an opt-in device admin with no policies, so Android refuses to uninstall Covey (and its Termux, packages and code) until the owner turns it off. */
package com.afzaltahir.covey

import android.app.Activity
import android.app.admin.DeviceAdminReceiver
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent

/** The admin component. It applies no policies; Android only blocks uninstalling it. */
class CoveyDeviceAdmin : DeviceAdminReceiver()

internal object UninstallGuard {
    fun component(context: Context) = ComponentName(context, CoveyDeviceAdmin::class.java)

    private fun dpm(context: Context) = context.getSystemService(DevicePolicyManager::class.java)

    fun active(context: Context): Boolean =
        runCatching { dpm(context)?.isAdminActive(component(context)) == true }.getOrDefault(false)

    /** The shell command Shizuku (shell) or Root use to turn it on without a prompt. */
    fun enableCommand(context: Context): String =
        "dpm set-active-admin --user current ${component(context).flattenToString()}"

    /** Standard: Android's own confirmation screen. */
    fun requestIntent(context: Context): Intent =
        Intent(DevicePolicyManager.ACTION_ADD_DEVICE_ADMIN)
            .putExtra(DevicePolicyManager.EXTRA_DEVICE_ADMIN, component(context))
            .putExtra(
                DevicePolicyManager.EXTRA_ADD_EXPLANATION,
                "Covey holds your Termux, packages and code. While this is on, Android will not " +
                    "uninstall Covey by accident. Covey uses no device-admin powers; turn it off in " +
                    "Covey's Settings → Data before uninstalling.",
            )

    fun disable(context: Context) {
        runCatching { dpm(context)?.removeActiveAdmin(component(context)) }
    }

    fun request(activity: Activity, privileged: (String) -> Boolean) {
        if (active(activity)) return
        if (privileged(enableCommand(activity)) && active(activity)) return
        activity.startActivity(requestIntent(activity))
    }
}
