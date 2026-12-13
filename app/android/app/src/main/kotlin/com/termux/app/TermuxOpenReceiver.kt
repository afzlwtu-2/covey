/** Termux's termux-open receiver and com.termux.files content provider, ported from termux-app so the unmodified termux-tools scripts (termux-open, xdg-open) work. */
package com.termux.app

import android.Manifest
import android.app.ActivityManager
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.ActivityNotFoundException
import android.content.BroadcastReceiver
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.os.ParcelFileDescriptor
import android.provider.OpenableColumns
import android.provider.Settings
import android.util.Log
import android.webkit.MimeTypeMap
import com.afzaltahir.covey.R
import com.afzaltahir.covey.TermuxPaths
import java.io.File
import java.io.FileNotFoundException
import java.io.IOException

/**
 * Receives `am broadcast -n com.termux/com.termux.app.TermuxOpenReceiver -a VIEW|SEND -d <path-or-url>`
 * from termux-tools' `termux-open` (also installed as `xdg-open`), as in termux-app's
 * `TermuxOpenReceiver`. URLs are opened as they are; a readable file is handed to the
 * opening app as `content://com.termux.files/<absolute path>` with a read grant.
 *
 * Covey differs from upstream in three places, all documented in the wiki:
 * an APK opened for viewing (no `--chooser`) goes to the system Package Installer through
 * `ACTION_INSTALL_PACKAGE` instead of a chooser that also lists archive apps, the
 * provider is not exported, so other apps read only the files they were granted, and a
 * request Android would block in the background becomes a notification to tap.
 */
class TermuxOpenReceiver : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent) {
        val data = intent.data
        if (data == null) {
            Log.e(LOG_TAG, "Called without intent data")
            return
        }
        val contentTypeExtra = intent.getStringExtra("content-type")
        val useChooser = intent.getBooleanExtra("chooser", false)
        val intentAction = intent.action ?: Intent.ACTION_VIEW
        if (intentAction != Intent.ACTION_SEND && intentAction != Intent.ACTION_VIEW) {
            Log.e(LOG_TAG, "Invalid action '$intentAction', using 'view'")
        }

        val scheme = data.scheme
        if (scheme != null && scheme != "file") {
            val urlIntent = Intent(intentAction, data)
            if (intentAction == Intent.ACTION_SEND) {
                urlIntent.putExtra(Intent.EXTRA_TEXT, data.toString())
                urlIntent.data = null
            } else if (contentTypeExtra != null) {
                urlIntent.setDataAndType(data, contentTypeExtra)
            }
            urlIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            start(context, urlIntent, data)
            return
        }

        val filePath = filePathWithFragment(data)
        if (filePath.isNullOrEmpty()) {
            Log.e(LOG_TAG, "filePath is null or empty")
            return
        }
        val fileToShare = File(filePath)
        if (!(fileToShare.isFile && fileToShare.canRead())) {
            Log.e(LOG_TAG, "Not a readable file: '${fileToShare.absolutePath}'")
            return
        }
        if (!isShareable(context, fileToShare)) {
            Log.e(LOG_TAG, "Not under the Termux files or shared storage: '${fileToShare.absolutePath}'")
            return
        }

        val contentTypeToUse = contentTypeExtra ?: mimeTypeFor(fileToShare.name) ?: "application/octet-stream"
        val uriToShare = contentUri(context, fileToShare)
        var sendIntent = Intent()
        sendIntent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION)
        if (intentAction == Intent.ACTION_SEND) {
            sendIntent.action = Intent.ACTION_SEND
            sendIntent.putExtra(Intent.EXTRA_STREAM, uriToShare)
            sendIntent.type = contentTypeToUse
        } else if (contentTypeToUse == APK_MIME && !useChooser) {
            // Covey: APKs go to the system Package Installer, not archive viewers.
            sendIntent.action = Intent.ACTION_INSTALL_PACKAGE
            sendIntent.setDataAndType(uriToShare, contentTypeToUse)
        } else {
            sendIntent.action = intentAction
            sendIntent.setDataAndType(uriToShare, contentTypeToUse)
        }
        if (useChooser) {
            sendIntent = Intent.createChooser(sendIntent, null).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        start(context, sendIntent, data, fileToShare.name, contentTypeToUse == APK_MIME && !useChooser)
    }

    private fun start(context: Context, intent: Intent, data: Uri, name: String? = null, install: Boolean = false) {
        // Android ignores activity starts from the background (termux-open over SSH or from a
        // script while Covey is not on screen). Upstream asks for Display over other apps;
        // without it, the request becomes a notification the owner taps.
        if (!onScreen() && !Settings.canDrawOverlays(context) &&
            notifyInstead(context, intent, name ?: data.toString(), install)
        ) return
        try {
            context.startActivity(intent)
        } catch (_: ActivityNotFoundException) {
            Log.e(LOG_TAG, "No app handles the url $data")
        } catch (e: SecurityException) {
            Log.e(LOG_TAG, "Android refused to open $data: ${e.message}")
        }
    }

    private fun onScreen(): Boolean {
        val state = ActivityManager.RunningAppProcessInfo()
        ActivityManager.getMyMemoryState(state)
        return state.importance <= ActivityManager.RunningAppProcessInfo.IMPORTANCE_FOREGROUND
    }

    private fun notifyInstead(context: Context, intent: Intent, name: String, install: Boolean): Boolean {
        if (Build.VERSION.SDK_INT >= 33 &&
            context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) return false
        val id = NOTIFICATION_BASE + (name.hashCode() and 0xfff)
        val tap = PendingIntent.getActivity(
            context, id, intent, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Open requests", NotificationManager.IMPORTANCE_HIGH))
        val notification = Notification.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_covey)
            .setContentTitle(if (install) "Tap to install $name" else "Tap to open $name")
            .setContentText("Android does not open it while Covey is in the background.")
            .setContentIntent(tap)
            .setAutoCancel(true)
            .setTimeoutAfter(OPEN_TIMEOUT_MS)
            .build()
        nm.notify(id, notification)
        Log.i(LOG_TAG, "Covey is in the background: posted a notification to open $name")
        return true
    }

    /**
     * Serves `content://com.termux.files/<absolute path>` for files under the Termux files
     * folder, shared storage and Covey's downloaded app updates, read-only. Mirrors
     * termux-app's `TermuxOpenReceiver.ContentProvider`; it also backs Covey's own
     * Open with and app-update installs.
     */
    class ContentProvider : android.content.ContentProvider() {

        override fun onCreate(): Boolean = true

        override fun query(uri: Uri, projection: Array<String>?, selection: String?, selectionArgs: Array<String>?, sortOrder: String?): Cursor {
            val file = checkedFile(uri)
            val columns = projection ?: arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE, "_id")
            val row = arrayOfNulls<Any>(columns.size)
            for (i in columns.indices) {
                row[i] = when (columns[i]) {
                    OpenableColumns.DISPLAY_NAME -> file.name
                    OpenableColumns.SIZE -> file.length()
                    "_id" -> 1
                    else -> null
                }
            }
            return MatrixCursor(columns).apply { addRow(row) }
        }

        override fun getType(uri: Uri): String? {
            val name = uri.lastPathSegment
            if (name.isNullOrEmpty()) return null
            return mimeTypeFor(name)
        }

        override fun insert(uri: Uri, values: ContentValues?): Uri? = null

        override fun delete(uri: Uri, selection: String?, selectionArgs: Array<String>?): Int = 0

        override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<String>?): Int = 0

        override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
            val file = checkedFile(uri)
            Log.d(LOG_TAG, "Open file request from $callingPackage for \"${file.path}\" with mode \"$mode\"")
            // Read-only: Covey and termux-open only ever grant read access.
            return ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
        }

        private fun checkedFile(uri: Uri): File {
            val context = context ?: throw FileNotFoundException("Provider not attached")
            val path = uri.path ?: throw FileNotFoundException("No path")
            val file = try {
                File(path).canonicalFile
            } catch (e: IOException) {
                throw IllegalArgumentException(e)
            }
            // See https://support.google.com/faqs/answer/7496913
            require(isShareable(context, file)) { "Invalid path: ${file.path}" }
            return file
        }
    }

    companion object {
        private const val LOG_TAG = "TermuxOpenReceiver"
        const val APK_MIME = "application/vnd.android.package-archive"
        private const val CHANNEL = "termux_open"
        private const val NOTIFICATION_BASE = 7600
        private const val OPEN_TIMEOUT_MS = 30 * 60 * 1000L

        /** `content://<package>.files/<absolute path>`, built with Uri.Builder as upstream's UriUtils.getContentUri does. */
        fun contentUri(context: Context, file: File): Uri = Uri.Builder()
            .scheme("content")
            .authority("${context.packageName}.files")
            .path(file.absolutePath)
            .build()

        fun mimeTypeFor(name: String): String? {
            val dot = name.lastIndexOf('.')
            if (dot < 0) return null
            return MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substring(dot + 1).lowercase())
        }

        private fun filePathWithFragment(uri: Uri): String? = joinFragment(uri.path, uri.fragment)

        /** Upstream's UriUtils.getUriFilePathWithFragment: a `#` in a plain path parses as a fragment. */
        internal fun joinFragment(path: String?, fragment: String?): String? {
            if (path == null) return null
            return if (fragment.isNullOrEmpty()) path else "$path#$fragment"
        }

        private fun roots(context: Context): List<File> = listOfNotNull(
            runCatching { File(TermuxPaths.dataDir(context.filesDir), "files").canonicalFile }.getOrNull(),
            runCatching { context.filesDir.canonicalFile }.getOrNull(),
            runCatching { Environment.getExternalStorageDirectory().canonicalFile }.getOrNull(),
            runCatching { File(context.cacheDir, "updates").canonicalFile }.getOrNull(),
        )

        /** Whether [file] (resolved through symlinks) lies under one of the shareable roots. */
        fun isShareable(context: Context, file: File): Boolean {
            val canonical = runCatching { file.canonicalFile }.getOrNull() ?: return false
            return isUnder(canonical, roots(context))
        }

        /** Whether the already canonical [file] is strictly inside one of [roots] (no prefix-only matches). */
        internal fun isUnder(file: File, roots: List<File>): Boolean =
            roots.any { root -> file.path.startsWith(root.path.trimEnd(File.separatorChar) + File.separator) }
    }
}
