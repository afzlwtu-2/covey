package com.afzaltahir.covey

import android.app.Application
import android.content.Context
import java.io.File

/**
 * TEMPORARY MIGRATION (added in 0.0.8): remove in 0.0.9, once every install has run it.
 *
 * Moves data written by earlier builds to the current names before anything opens it:
 * the state folder (identity, pairings, database) and the settings files.
 */
class CoveyApplication : Application() {
    override fun attachBaseContext(base: Context) {
        super.attachBaseContext(base)
        runCatching { migrateEarlierNames(base) }
    }

    companion object {
        /** Settings files and folders from before the rename. */
        private const val EARLIER_PREFIX = "devicebridge"

        /** The current name of a settings file, or [name] when it never changed. */
        fun currentPrefsName(name: String): String =
            if (name.startsWith("$EARLIER_PREFIX-")) "covey-" + name.removePrefix("$EARLIER_PREFIX-") else name

        /** The name an earlier build gave a current settings file. */
        fun earlierPrefsName(name: String): String =
            if (name.startsWith("covey-")) "$EARLIER_PREFIX-" + name.removePrefix("covey-") else name

        const val EARLIER_STATE_DIR = EARLIER_PREFIX

        fun migrateEarlierNames(context: Context) {
            val earlier = File(context.filesDir, EARLIER_STATE_DIR)
            val current = File(context.filesDir, "covey")
            if (earlier.isDirectory && !current.exists()) earlier.renameTo(current)
            val prefs = File(context.applicationInfo.dataDir, "shared_prefs")
            prefs.listFiles()?.forEach { file ->
                if (file.name.startsWith("$EARLIER_PREFIX-") && file.extension == "xml") {
                    val target = File(prefs, currentPrefsName(file.name))
                    if (!target.exists()) file.renameTo(target)
                }
            }
            File(context.cacheDir, "$EARLIER_PREFIX-share").deleteRecursively()
        }
    }
}
