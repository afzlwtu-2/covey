package com.afzaltahir.covey

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.Settings
import android.util.Log
import io.flutter.plugin.common.MethodChannel
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.io.InputStream
import java.util.concurrent.Executor
import java.util.concurrent.TimeUnit

/**
 * Backs up and restores Covey's own data (identity, pairings, settings,
 * vaults, shares, sync and private network state) with the Go core's
 * encrypted `app-backup` format, so the app can be reinstalled, even under a
 * new package name, without pairing every device again.
 */
internal class AppBackup(
    private val activity: Activity,
    private val worker: Executor,
    private val checksum: (InputStream) -> String,
    /** Stops the agent, Tailscale and WireGuard; returns a function that resumes them. */
    private val suspendRuntime: () -> (() -> Unit),
) {
    private data class Pending(val restore: Boolean, val passphrase: String, val received: Boolean, val allowOther: Boolean, val reply: MethodChannel.Result)

    private var pending: Pending? = null
    private var lastRestoreUri: Uri? = null
    private val state get() = File(activity.filesDir, "covey")

    fun create(passphrase: String?, received: Boolean, reply: MethodChannel.Result) {
        if (!start(passphrase, reply)) return
        pending = Pending(false, passphrase!!, received, false, reply)
        val stamp = java.time.LocalDateTime.now().format(java.time.format.DateTimeFormatter.ofPattern("yyyyMMdd-HHmmss"))
        open(Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
            .setType("application/octet-stream").putExtra(Intent.EXTRA_TITLE, "covey-backup-$stamp.coveybak"))
    }

    /** With [reuse], restores the file chosen last time (after a confirmation). */
    fun restore(passphrase: String?, allowOther: Boolean, reuse: Boolean, reply: MethodChannel.Result) {
        if (!start(passphrase, reply)) return
        val job = Pending(true, passphrase!!, false, allowOther, reply)
        val uri = lastRestoreUri
        if (reuse && uri != null) {
            pending = job
            runJob(job, uri)
            return
        }
        pending = job
        open(Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"))
    }

    private fun start(passphrase: String?, reply: MethodChannel.Result): Boolean {
        if (pending != null) {
            reply.error("backup_busy", "A backup or restore is already running.", null)
            return false
        }
        if (passphrase == null || passphrase.length < 8 || passphrase.contains('\n')) {
            reply.error("weak_passphrase", "Use a passphrase of at least 8 characters.", null)
            return false
        }
        return true
    }

    private fun open(intent: Intent) {
        try {
            activity.startActivityForResult(intent, REQUEST)
        } catch (error: Exception) {
            finish { it.error("backup_picker_failed", error.message, null) }
        }
    }

    fun handle(request: Int, resultCode: Int, data: Intent?): Boolean {
        if (request != REQUEST) return false
        val job = pending ?: return true
        val uri = data?.data
        if (resultCode != Activity.RESULT_OK || uri == null) {
            finish { it.success(null) }
            return true
        }
        if (job.restore) lastRestoreUri = uri
        runJob(job, uri)
        return true
    }

    private fun runJob(job: Pending, uri: Uri) {
        worker.execute {
            try {
                val result = if (job.restore) runRestore(job, uri) else runCreate(job, uri)
                activity.runOnUiThread { finish { it.success(result) } }
                if (job.restore) restartSoon()
            } catch (error: Exception) {
                Log.w("Covey.AppBackup", "App backup operation failed", error)
                if (!job.restore) runCatching { DocumentsContract.deleteDocument(activity.contentResolver, uri) }
                val message = error.message ?: error.javaClass.simpleName
                val code = message.substringBefore(':').takeIf { it in CODES } ?: "app_backup_failed"
                activity.runOnUiThread { finish { it.error(code, message.substringAfter(": ", message), null) } }
            }
        }
    }

    private fun deviceMarker(): String =
        Settings.Secure.getString(activity.contentResolver, Settings.Secure.ANDROID_ID).orEmpty()

    private fun command(vararg args: String): MutableList<String> {
        val cli = GoBinaryManager.resolve(activity.applicationContext, "core")
        return mutableListOf(cli.path, "--state", state.path, "app-backup", *args, "--device", deviceMarker())
    }

    private fun runCreate(job: Pending, uri: Uri): Map<String, Any?> {
        val prefsFile = File(state, PREFS_FILE)
        writePrefs(prefsFile)
        val errors = File.createTempFile("app-backup-", ".log", activity.cacheDir)
        try {
            val cmd = command("create")
            if (job.received) cmd.add("--received")
            val child = ProcessBuilder(cmd).redirectError(errors).start()
            try {
                child.outputStream.use { it.write((job.passphrase + "\n").toByteArray()) }
                val written = child.inputStream.use { input ->
                    activity.contentResolver.openOutputStream(uri, "w")?.use { out -> input.copyTo(out, 128 * 1024) }
                        ?: error("Cannot write the selected file.")
                }
                check(child.waitFor(10, TimeUnit.MINUTES)) { "The backup timed out." }
                val diagnostic = errors.readText().trim()
                check(child.exitValue() == 0) { failure(diagnostic) }
                val report = JSONObject(diagnostic)
                // Read the saved document back: what Android stored must match.
                val actual = readDocument(uri, checksum)
                check(actual == report.getString("xxh64")) { "The saved backup failed XXH64 verification." }
                return mapOf("files" to report.optInt("files"), "bytes" to report.optLong("bytes"), "size" to written, "xxh64" to actual)
            } finally {
                if (child.isAlive) child.destroyForcibly()
            }
        } finally {
            errors.delete()
            prefsFile.delete()
        }
    }

    private fun runRestore(job: Pending, uri: Uri): Map<String, Any?> =
        restoreFrom(job) { out -> readDocument(uri) { it.copyTo(out, 128 * 1024) } }

    private fun restoreFrom(job: Pending, copy: (java.io.OutputStream) -> Unit): Map<String, Any?> {
        val resume = suspendRuntime()
        var restored = false
        try {
            // The agent and sidecars stop asynchronously; the core refuses to
            // restore while any of them still uses the data.
            var attempt = 0
            while (true) {
                try {
                    val report = restoreOnce(job, copy)
                    restored = true
                    // A backup made with the CLI carries no app settings; put the
                    // agent, Tailscale and WireGuard back as they were instead of
                    // leaving them switched off by the suspend above.
                    if (!applyPrefs(File(state, PREFS_FILE))) resume()
                    return mapOf(
                        "app_version" to report.optJSONObject("manifest")?.optString("app_version"),
                        "created_utc" to report.optJSONObject("manifest")?.optString("created_utc"),
                        "rewritten" to report.optInt("rewritten"),
                    )
                } catch (error: IllegalStateException) {
                    if (!error.message.orEmpty().startsWith("agent_running") || ++attempt >= 15) throw error
                    Thread.sleep(1000)
                }
            }
        } finally {
            if (!restored) resume()
        }
    }

    private fun restoreOnce(job: Pending, copyBackup: (java.io.OutputStream) -> Unit): JSONObject {
        val errors = File.createTempFile("app-restore-", ".log", activity.cacheDir)
        try {
            val cmd = command("restore")
            if (job.allowOther) cmd.add("--allow-other-device")
            val child = ProcessBuilder(cmd).redirectError(errors).start()
            try {
                val copy = runCatching {
                    child.outputStream.use { out ->
                        out.write((job.passphrase + "\n").toByteArray())
                        copyBackup(out)
                    }
                }
                val response = child.inputStream.bufferedReader().use { it.readText() }
                check(child.waitFor(10, TimeUnit.MINUTES)) { "The restore timed out." }
                if (child.exitValue() != 0) throw IllegalStateException(failure(errors.readText().trim() + response))
                copy.getOrThrow()
                return JSONObject(response)
            } finally {
                if (child.isAlive) child.destroyForcibly()
            }
        } finally {
            errors.delete()
        }
    }

    private fun <T> readDocument(uri: Uri, read: (InputStream) -> T): T {
        val resolver = activity.contentResolver
        val input = try {
            resolver.openInputStream(uri)
        } catch (error: NullPointerException) {
            // Some ExternalStorageProvider builds fail on a read-only open;
            // a read/write descriptor opens the same document untruncated.
            if (uri.authority != "com.android.externalstorage.documents") throw error
            resolver.openFileDescriptor(uri, "rw")?.let { android.os.ParcelFileDescriptor.AutoCloseInputStream(it) }
        } ?: error("Cannot read the backup document.")
        return input.use(read)
    }

    private fun failure(diagnostic: String): String {
        val message = runCatching { JSONObject(diagnostic.lines().first { it.trim().startsWith("{") }).optString("message") }.getOrNull()
        return message?.takeIf { it.isNotBlank() } ?: diagnostic.ifBlank { "The operation failed." }
    }

    /** Settings that describe the owner's choices, not this install's runtime. */
    private fun writePrefs(file: File) {
        val root = JSONObject()
        for (name in PREFS) {
            val values = JSONObject()
            for ((key, value) in activity.getSharedPreferences(name, Context.MODE_PRIVATE).all) {
                val typed = JSONObject()
                when (value) {
                    is Boolean -> typed.put("t", "b").put("v", value)
                    is Int -> typed.put("t", "i").put("v", value)
                    is Long -> typed.put("t", "l").put("v", value)
                    is Float -> typed.put("t", "f").put("v", value.toDouble())
                    is String -> typed.put("t", "s").put("v", value)
                    is Set<*> -> typed.put("t", "set").put("v", JSONArray(value.map { it.toString() }))
                    else -> continue
                }
                values.put(key, typed)
            }
            root.put(name, values)
        }
        file.writeText(root.toString())
    }

    /** Applies the backed-up app settings; false when the backup has none. */
    private fun applyPrefs(file: File): Boolean {
        if (!file.exists()) return false
        try {
            val root = JSONObject(file.readText())
            for (name in PREFS) {
                val values = root.optJSONObject(name) ?: continue
                val editor = activity.getSharedPreferences(name, Context.MODE_PRIVATE).edit().clear()
                for (key in values.keys()) {
                    val typed = values.getJSONObject(key)
                    when (typed.optString("t")) {
                        "b" -> editor.putBoolean(key, typed.getBoolean("v"))
                        "i" -> editor.putInt(key, typed.getInt("v"))
                        "l" -> editor.putLong(key, typed.getLong("v"))
                        "f" -> editor.putFloat(key, typed.getDouble("v").toFloat())
                        "s" -> editor.putString(key, typed.getString("v"))
                        "set" -> {
                            val array = typed.getJSONArray("v")
                            editor.putStringSet(key, (0 until array.length()).map { array.getString(it) }.toSet())
                        }
                    }
                }
                // Root and Shizuku grants belong to this install; they are
                // verified live again before use.
                editor.remove("root_status")
                editor.commit()
            }
            return true
        } catch (error: org.json.JSONException) {
            Log.w("Covey.AppBackup", "Ignoring unreadable app settings in the backup", error)
            return false
        } finally {
            file.delete()
        }
    }

    /** Starts the app again so that every component reads the restored data. */
    private fun restartSoon() {
        activity.runOnUiThread {
            android.os.Handler(android.os.Looper.getMainLooper()).postDelayed({
                activity.stopService(Intent(activity, BackgroundService::class.java))
                val launch = activity.packageManager.getLaunchIntentForPackage(activity.packageName)
                    ?.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK)
                if (launch != null) activity.startActivity(launch)
                Runtime.getRuntime().exit(0)
            }, 1500)
        }
    }

    private fun finish(complete: (MethodChannel.Result) -> Unit) {
        val job = pending ?: return
        pending = null
        complete(job.reply)
    }

    companion object {
        private const val REQUEST = 412
        private const val PREFS_FILE = "app-prefs.json"
        private val CODES = setOf("other_device", "wrong_passphrase", "not_backup", "agent_running")
        private val PREFS = listOf(
            DeviceSettings.PREFS_NAME, "covey-tailnet", "covey-wireguard",
            "covey-lan", "covey-voice-keyboard", "termux-backup",
        )
    }
}
