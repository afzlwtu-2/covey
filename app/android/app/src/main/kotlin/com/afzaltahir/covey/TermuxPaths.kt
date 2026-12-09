// Termux's folders inside Covey, which installs as com.termux so they match the paths compiled into Termux packages.
package com.afzaltahir.covey

import android.content.Context
import java.io.File

/**
 * The built-in Termux uses Termux's own layout: `<data>/files/usr`,
 * `<data>/files/home` and `<data>/cache`. For the primary user the data folder
 * is spelled `/data/data/<package>`, as in Termux's packages and in the Go
 * bootstrap (`androidTermuxDirs`); `/data/user/0` links to it.
 */
internal object TermuxPaths {
    fun dataDir(filesDir: File): File {
        val data = filesDir.absoluteFile.parentFile ?: return filesDir
        val pkg = data.path.removePrefix("/data/user/0/")
        return if (pkg != data.path && pkg.isNotEmpty() && '/' !in pkg) File("/data/data/$pkg") else data
    }

    fun prefix(context: Context) = prefix(context.filesDir)

    fun home(context: Context) = home(context.filesDir)

    fun prefix(filesDir: File) = File(dataDir(filesDir), "files/usr")

    fun home(filesDir: File) = File(dataDir(filesDir), "files/home")
}
