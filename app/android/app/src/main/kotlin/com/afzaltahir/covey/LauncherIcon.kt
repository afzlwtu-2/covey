package com.afzaltahir.covey

import android.content.ComponentName
import android.content.Context
import android.content.pm.PackageManager

/**
 * The launcher icon can follow the app theme: each variant is an
 * activity-alias, and exactly one is enabled. Off by default, because some
 * launchers drop the home-screen shortcut when the enabled alias changes.
 * The switch happens when the owner leaves Covey, because Android closes a
 * task whose launcher entry is disabled.
 */
internal object LauncherIcon {
    const val PREF = "theme_icon"
    private const val VARIANT_PREF = "theme_icon_variant"
    private val variants = listOf("matte", "night", "light", "dark", "amoled", "green", "red", "circuit")

    private fun component(context: Context, variant: String) = ComponentName(
        context.packageName,
        "${MainActivity::class.java.`package`!!.name}.Launcher${variant.replaceFirstChar { it.uppercase() }}",
    )

    /** Records the theme's variant; [commit] shows it once the owner leaves Covey. */
    fun apply(context: Context, variant: String? = null) {
        val prefs = context.getSharedPreferences("devicebridge-settings", Context.MODE_PRIVATE)
        if (variant != null && variant in variants) prefs.edit().putString(VARIANT_PREF, variant).apply()
    }

    /**
     * Switches the enabled launcher entry. Android closes a task whose
     * launcher entry is disabled, so this runs only when the owner leaves
     * the app (Home or Recents), never while Covey is on screen.
     */
    fun commit(context: Context) {
        val prefs = context.getSharedPreferences("devicebridge-settings", Context.MODE_PRIVATE)
        val wanted = prefs.getString(VARIANT_PREF, "matte")?.takeIf { it in variants } ?: "matte"
        val target = if (prefs.getBoolean(PREF, false)) wanted else "matte"
        val pm = context.packageManager
        fun enabled(v: String): Boolean = when (pm.getComponentEnabledSetting(component(context, v))) {
            PackageManager.COMPONENT_ENABLED_STATE_ENABLED -> true
            PackageManager.COMPONENT_ENABLED_STATE_DEFAULT -> v == "matte"
            else -> false
        }
        // Enable the new entry first so the app is never without one.
        if (!enabled(target)) {
            pm.setComponentEnabledSetting(component(context, target),
                PackageManager.COMPONENT_ENABLED_STATE_ENABLED, PackageManager.DONT_KILL_APP)
        }
        for (v in variants) {
            if (v != target && enabled(v)) {
                pm.setComponentEnabledSetting(component(context, v),
                    PackageManager.COMPONENT_ENABLED_STATE_DISABLED, PackageManager.DONT_KILL_APP)
            }
        }
    }
}
