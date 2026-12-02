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

    private fun restoreFrom(job: Pending, extraPrefs: File? = null, copy: (java.io.OutputStream) -> Unit): Map<String, Any?> {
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
                    if (extraPrefs != null) extraPrefs.copyTo(File(state, PREFS_FILE), overwrite = true)
                    applyPrefs(File(state, PREFS_FILE))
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

    /**
     * Root: moves the data of the previous app (package
     * dev.devicebridge.devicebridge), which predates data backups, into Covey.
     * Covey's own core runs under the old app's UID to write an encrypted
     * backup of its data (and optionally Termux Home); Covey then restores it
     * like a backup file and imports the old app's Android settings.
     */
    fun importLegacy(includeTermux: Boolean, reply: MethodChannel.Result) {
        if (pending != null) {
            reply.error("backup_busy", "A backup or restore is already running.", null)
            return
        }
        val passphrase = java.util.UUID.randomUUID().toString() + java.util.UUID.randomUUID().toString()
        val job = Pending(true, passphrase, false, true, reply)
        pending = job
        worker.execute {
            try {
                val result = runLegacyImport(job, includeTermux)
                activity.runOnUiThread { finish { it.success(result) } }
                restartSoon()
            } catch (error: Exception) {
                Log.w("Covey.AppBackup", "Import from the old app failed", error)
                val message = error.message ?: error.javaClass.simpleName
                val code = message.substringBefore(':').takeIf { it in CODES + setOf("no_root", "no_old_app") } ?: "app_backup_failed"
                activity.runOnUiThread { finish { it.error(code, message.substringAfter(": ", message), null) } }
            }
        }
    }

    private fun rootShell(vararg command: String, input: ByteArray? = null, output: File? = null, timeoutMinutes: Long = 10): Pair<Int, String> {
        val builder = ProcessBuilder(*command)
        if (output != null) builder.redirectOutput(output)
        val errors = File.createTempFile("legacy-", ".log", activity.cacheDir)
        builder.redirectError(errors)
        try {
            val child = builder.start()
            try {
                child.outputStream.use { if (input != null) it.write(input) }
                val text = if (output == null) child.inputStream.bufferedReader().use { it.readText() } else ""
                if (!child.waitFor(timeoutMinutes, TimeUnit.MINUTES)) error("The old app did not respond in time.")
                return child.exitValue() to (text + errors.readText())
            } finally {
                if (child.isAlive) child.destroyForcibly()
            }
        } finally {
            errors.delete()
        }
    }

    private fun runLegacyImport(job: Pending, includeTermux: Boolean): Map<String, Any?> {
        val root = rootShell("su", "-c", "id -u").second.trim()
        if (root != "0" || !activity.getSharedPreferences("covey-settings", Context.MODE_PRIVATE).getBoolean("root_enabled", false)) {
            error("no_root: Enable Root access in Settings first. Without Root, Android keeps the old app's data private.")
        }
        val oldApp = "/data/user/0/$LEGACY_PACKAGE"
        val oldState = "$oldApp/files/${CoveyApplication.EARLIER_STATE_DIR}"
        val uid = rootShell("su", "-c", "test -f $oldState/state.db && stat -c %u $oldApp").second.trim().toIntOrNull()
            ?: error("no_old_app: The previous app or its data was not found on this phone.")
        // Stop the old app and anything it left running so its data is quiet.
        rootShell("su", "-c", "am force-stop $LEGACY_PACKAGE")
        StaleAgents.stopWithRoot(activity.applicationContext)
        val cli = GoBinaryManager.bundled(activity.applicationContext, "core").path
        val backup = File(activity.cacheDir, "legacy-import.coveybak")
        val termux = File(activity.cacheDir, "legacy-termux.tar.gz")
        val prefs = File(activity.cacheDir, "legacy-prefs.json")
        try {
            val (code, log) = rootShell("su", "$uid", "-c", "$cli --state $oldState app-backup create --device legacy",
                input = (job.passphrase + "\n").toByteArray(), output = backup)
            if (code != 0 || backup.length() == 0L) error(failure(log))
            writeLegacyPrefs(oldApp, prefs)
            var termuxMoved = false
            if (includeTermux) {
                val (termuxCode, _) = rootShell("su", "$uid", "-c", "$cli --state $oldState termux-backup create", output = termux)
                termuxMoved = termuxCode == 0 && termux.length() > 0
            }
            val result = restoreFrom(job, prefs) { out -> backup.inputStream().use { it.copyTo(out, 128 * 1024) } }
            if (termuxMoved) {
                val own = GoBinaryManager.resolve(activity.applicationContext, "core")
                val child = ProcessBuilder(own.path, "--state", state.path, "termux-backup", "restore")
                    .redirectInput(termux).redirectErrorStream(true).start()
                val text = child.inputStream.bufferedReader().use { it.readText() }
                if (!child.waitFor(10, TimeUnit.MINUTES) || child.exitValue() != 0) {
                    Log.w("Covey.AppBackup", "Termux Home was not moved: ${text.take(300)}")
                    termuxMoved = false
                }
            }
            return result + mapOf("termux_moved" to termuxMoved, "legacy_package" to LEGACY_PACKAGE)
        } finally {
            backup.delete()
            termux.delete()
            prefs.delete()
        }
    }

    /** Reads the old app's settings files (Android XML) with Root. */
    private fun writeLegacyPrefs(oldApp: String, target: File) {
        val root = JSONObject()
        for (name in PREFS) {
            val (code, xml) = rootShell("su", "-c", "cat $oldApp/shared_prefs/${CoveyApplication.earlierPrefsName(name)}.xml")
            if (code != 0 || !xml.trimStart().startsWith("<?xml")) continue
            val values = JSONObject()
            val parser = android.util.Xml.newPullParser()
            parser.setInput(java.io.StringReader(xml))
            var setName: String? = null
            var setValues: JSONArray? = null
            while (parser.next() != org.xmlpull.v1.XmlPullParser.END_DOCUMENT) {
                when (parser.eventType) {
                    org.xmlpull.v1.XmlPullParser.START_TAG -> {
                        val key = parser.getAttributeValue(null, "name")
                        val value = parser.getAttributeValue(null, "value")
                        when (parser.name) {
                            "boolean" -> values.put(key, JSONObject().put("t", "b").put("v", value == "true"))
                            "int" -> values.put(key, JSONObject().put("t", "i").put("v", value.toInt()))
                            "long" -> values.put(key, JSONObject().put("t", "l").put("v", value.toLong()))
                            "float" -> values.put(key, JSONObject().put("t", "f").put("v", value.toDouble()))
                            "string" -> if (setName != null) setValues?.put(parser.nextText())
                                else values.put(key, JSONObject().put("t", "s").put("v", parser.nextText()))
                            "set" -> { setName = key; setValues = JSONArray() }
                        }
                    }
                    org.xmlpull.v1.XmlPullParser.END_TAG -> if (parser.name == "set" && setName != null) {
                        values.put(setName, JSONObject().put("t", "set").put("v", setValues))
                        setName = null
                    }
                }
            }
            root.put(name, values)
        }
        target.writeText(root.toString())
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

    private fun applyPrefs(file: File) {
        if (!file.exists()) return
        try {
            val root = JSONObject(file.readText())
            for (name in PREFS) {
                val values = root.optJSONObject(name) ?: root.optJSONObject(CoveyApplication.earlierPrefsName(name)) ?: continue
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
        const val LEGACY_PACKAGE = "dev.devicebridge.devicebridge"
        private const val PREFS_FILE = "app-prefs.json"
        private val CODES = setOf("other_device", "wrong_passphrase", "not_backup", "agent_running")
        private val PREFS = listOf(
            "covey-settings", "covey-tailnet", "covey-wireguard",
            "covey-lan", "covey-voice-keyboard", "termux-backup",
        )
    }
}
