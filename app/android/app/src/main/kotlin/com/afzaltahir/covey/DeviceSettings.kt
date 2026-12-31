package com.afzaltahir.covey

import android.content.Context
import android.content.SharedPreferences
import android.content.pm.PackageManager
import io.flutter.plugin.common.MethodChannel
import rikka.shizuku.Shizuku
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/** Permission opt-ins and execution-mode settings. Never assumes stale root grants. */
class DeviceSettings(
    private val context: Context,
    private val onPrivilegedAccess: () -> Unit = {},
    private val deliver: (() -> Unit) -> Unit,
) {
    private val prefs = prefs(context)
    private val worker = Executors.newSingleThreadExecutor()
    private var pending: MethodChannel.Result? = null
    private val permissionListener = Shizuku.OnRequestPermissionResultListener { code, grant ->
        if (code == 713) {
            val granted = grant == PackageManager.PERMISSION_GRANTED
            prefs.edit().putBoolean("shizuku_enabled", granted).apply()
            worker.execute {
                if (granted) onPrivilegedAccess()
                val snapshot = read()
                deliver {
                    pending?.success(snapshot)
                    pending = null
                }
            }
        }
    }

    init {
        Shizuku.addRequestPermissionResultListener(permissionListener)
    }

    fun close() {
        Shizuku.removeRequestPermissionResultListener(permissionListener)
        pending?.error("closed", "Settings closed before permission was returned", null)
        pending = null
        worker.shutdownNow()
    }

    fun verifyRootEnabled(forceRefresh: Boolean = false): Boolean =
        isRootVerified(context, forceRefresh)

    fun startupSettings(): Map<String, Any?> = mapOf(
        "debug_mode" to prefs.getBoolean("debug_mode", true),
        "theme_pack" to (prefs.getString("theme_pack", "") ?: ""),
        "hidden_modules" to (prefs.getString("hidden_modules", "") ?: ""),
        "matte_items" to (prefs.getString("matte_items", "") ?: ""),
        "matte_night" to prefs.getBoolean("matte_night", false),
        "amoled_config" to (prefs.getString("amoled_config", "") ?: ""),
        "circuit_config" to (prefs.getString("circuit_config", "") ?: ""),
        "keyboard_decoration" to (prefs.getString("keyboard_decoration", "") ?: ""),
        "chat_stats_interval_ms" to (prefs.getString("chat_stats_interval_ms", "") ?: ""),
        "chat_focus_mode" to (prefs.getString("chat_focus_mode", "") ?: ""),
        "chat_requests_panel" to (prefs.getString("chat_requests_panel", "") ?: ""),
        "terminal_keyboard_config" to (
            prefs.getString("terminal_keyboard_config", null)
                ?: prefs.getString("termux_keyboard_config", "")
                ?: ""
        ),
    )

    fun autoEnableShizukuIfAlreadyGranted(): Boolean {
        if (prefs.contains("shizuku_enabled")) return prefs.getBoolean("shizuku_enabled", false)
        val running = try { Shizuku.pingBinder() } catch (_: Exception) { false }
        val granted = running && try {
            Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED
        } catch (_: Exception) { false }
        if (granted) {
            prefs.edit().putBoolean("shizuku_enabled", true).apply()
        }
        return granted
    }

    fun isShizukuEnabledAndGranted(): Boolean = isShizukuActive(context)

    fun read(): Map<String, Any?> {
        autoEnableShizukuIfAlreadyGranted()
        val running = try { Shizuku.pingBinder() } catch (_: Exception) { false }
        val shizukuGranted = running && try { Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED } catch (_: Exception) { false }
        val rootVerified = verifyRootEnabled(forceRefresh = true)
        val shizukuEnabled = prefs.getBoolean("shizuku_enabled", false) && shizukuGranted
        val shizukuUid = if (shizukuGranted) try { Shizuku.getUid() } catch (_: Exception) { -1 } else -1
        val executionMode = when {
            rootVerified -> "root"
            shizukuEnabled -> "shizuku"
            else -> "standard"
        }
        return mapOf(
            "android" to true,
            "keep_awake" to prefs.getBoolean("keep_awake", false),
            // The terminal's browser pane: last page, desktop site, agent control (off by default).
            "terminal_browser_url" to (prefs.getString("terminal_browser_url", "") ?: ""),
            CoveySpeaker.PREF to (prefs.getString(CoveySpeaker.PREF, "") ?: ""),
            "terminal_browser_desktop" to prefs.getBoolean("terminal_browser_desktop", true),
            "terminal_browser_cdp" to prefs.getBoolean("terminal_browser_cdp", false),
            "terminal_browser_autohide" to prefs.getBoolean("terminal_browser_autohide", false),
            "show_hidden" to prefs.getBoolean("show_hidden", false),
            "agents_layout" to (prefs.getString("agents_layout", "") ?: ""),
            // Antigravity's "other models" limit windows in every limits list (eye button).
            "show_other_model_limits" to prefs.getBoolean("show_other_model_limits", false),
            "verbose_logging" to prefs.getBoolean("verbose_logging", verboseDefault(context)),
            "permissions_wizard_done" to prefs.getBoolean("permissions_wizard_done", false),
            "execution_mode" to executionMode,
            "root_enabled" to rootVerified,
            "root_verified" to rootVerified,
            "root_status" to (prefs.getString("root_status", "Not requested") ?: "Not requested"),
            "root_feature_direct_link" to (rootVerified && prefs.getBoolean("root_feature_direct_link", true)),
            "root_feature_neighbors" to (rootVerified && prefs.getBoolean("root_feature_neighbors", true)),
            "root_feature_shell_diag" to (rootVerified && prefs.getBoolean("root_feature_shell_diag", false)),
            "root_feature_keep_terminal" to (rootVerified && prefs.getBoolean("root_feature_keep_terminal", false)),
            ShellUserServer.PREF_ROOT to (rootVerified && prefs.getBoolean(ShellUserServer.PREF_ROOT, true)),
            "shizuku_enabled" to shizukuEnabled,
            "shizuku_running" to running,
            "shizuku_uid" to shizukuUid,
            "shizuku_status" to if (!running) {
                "Service not running"
            } else if (shizukuGranted) {
                "Permission granted · ${if (shizukuUid == 0) "root" else "ADB shell"}"
            } else {
                "Permission required"
            },
            "shizuku_feature_direct_link" to (shizukuEnabled && prefs.getBoolean("shizuku_feature_direct_link", true)),
            "shizuku_feature_wifi_join" to (shizukuEnabled && prefs.getBoolean("shizuku_feature_wifi_join", true)),
            ShellUserServer.PREF_SHIZUKU to (shizukuEnabled && prefs.getBoolean(ShellUserServer.PREF_SHIZUKU, true)),
            "tsnet_socks5_enabled" to prefs.getBoolean("tsnet_socks5_enabled", false),
            "tsnet_socks5_port" to prefs.getInt("tsnet_socks5_port", 1055).coerceIn(1024, 65535),
            "tsnet_exit_node_id" to (prefs.getString("tsnet_exit_node_id", "") ?: ""),
            "agent_enabled" to prefs.getBoolean("agent_enabled", true),
            BackgroundService.PREF to prefs.getBoolean(BackgroundService.PREF, true),
            KeepAwake.PREF to prefs.getBoolean(KeepAwake.PREF, false),
            "keep_awake_reason" to KeepAwake.reason(),
            LauncherIcon.PREF to prefs.getBoolean(LauncherIcon.PREF, false),
            "battery_unrestricted" to BackgroundService.ignoringBatteryOptimizations(context),
            "tsnet_ssh_enabled" to prefs.getBoolean("tsnet_ssh_enabled", true),
            "tsnet_openssh_enabled" to prefs.getBoolean("tsnet_openssh_enabled", false),
        ) + SelfAdb.snapshot(context, rootVerified) + startupSettings()
    }

    /**
     * What the tailnet helper and Termux's sshd run with. Every way to open a shell here over
     * SSH belongs to the Remote terminal add-on: without it they stay off, whatever is saved.
     */
    fun tsnetConfig(): Map<String, Any> {
        val remoteTerminal = hasAddon(context, "terminal")
        return mapOf(
            "socks5_enabled" to prefs.getBoolean("tsnet_socks5_enabled", false),
            "socks5_port" to prefs.getInt("tsnet_socks5_port", 1055).coerceIn(1024, 65535),
            "exit_node_id" to (prefs.getString("tsnet_exit_node_id", "") ?: "").trim(),
            "tailscale_ssh_enabled" to (remoteTerminal && prefs.getBoolean("tsnet_ssh_enabled", true)),
            "openssh_enabled" to (remoteTerminal && prefs.getBoolean("tsnet_openssh_enabled", false)),
        )
    }

    fun rootDiagnosticsEnabled(): Boolean =
        prefs.getBoolean("root_feature_shell_diag", false) && verifyRootEnabled()

    fun detachedTerminalEnabled(): Boolean =
        prefs.getBoolean("root_feature_keep_terminal", false) && verifyRootEnabled(forceRefresh = true)

    fun update(values: Map<String, Any?>, result: MethodChannel.Result) {
        for ((key, value) in values) {
            val ok = when (key) {
                "matte_items" -> value is String && value.length <= 32768
                "amoled_config",
                "circuit_config",
                "keyboard_decoration",
                "terminal_keyboard_config",
                "termux_keyboard_config" -> value is String && value.length <= 8192
                "tsnet_exit_node_id" -> value is String && value.length <= 1024
                ADDONS -> value is String && value.length <= 8192
                "theme_pack", "hidden_modules", "agents_layout" -> value is String && value.length <= 1024
                "chat_stats_interval_ms" ->
                    value is String && value.length <= 16 && value.toIntOrNull()?.let { it in 0..600000 } == true
                "chat_focus_mode",
                "chat_requests_panel" -> value == "0" || value == "1"
                "terminal_browser_url" -> value is String && value.length <= 8192
                CoveySpeaker.PREF -> value is String && value.length <= 2048
                "tsnet_socks5_port" -> value is Number && value.toInt() in 1024..65535
                "keep_awake",
                "show_hidden",
                "show_other_model_limits",
                "verbose_logging",
                "debug_mode",
                "matte_night",
                "permissions_wizard_done",
                "root_enabled",
                "root_feature_direct_link",
                "root_feature_neighbors",
                "root_feature_shell_diag",
                "root_feature_keep_terminal",
                ShellUserServer.PREF_ROOT,
                SelfAdb.PREF,
                SelfAdb.PREF_ROOT_TCP,
                "shizuku_enabled",
                "shizuku_feature_direct_link",
                "shizuku_feature_wifi_join",
                ShellUserServer.PREF_SHIZUKU,
                "tsnet_socks5_enabled",
                "agent_enabled",
                BackgroundService.PREF,
                KeepAwake.PREF,
                LauncherIcon.PREF,
                "tsnet_ssh_enabled",
                "terminal_browser_cdp",
                "terminal_browser_desktop",
                "terminal_browser_autohide",
                "tsnet_openssh_enabled" -> value is Boolean
                else -> false
            }
            if (!ok) {
                result.error("invalid_setting", "Unknown setting or invalid value: $key", null)
                return
            }
        }
        if (values["root_enabled"] == false) {
            invalidateRootCache(false)
        }
        if (values[SelfAdb.PREF] == true && !TermuxBootstrap.hasBase(context)) {
            result.error("terminal_missing", "Set up Terminal first: Local ADB works inside it", null)
            return
        }
        val tryingRootFeature = listOf(
            "root_feature_direct_link",
            "root_feature_neighbors",
            "root_feature_shell_diag",
            "root_feature_keep_terminal",
            ShellUserServer.PREF_ROOT,
            SelfAdb.PREF_ROOT_TCP,
        ).any { values[it] == true }
        if (tryingRootFeature && values["root_enabled"] != true && !verifyRootEnabled(forceRefresh = false)) {
            result.error("root_disabled", "Enable Root access in Settings first", null)
            return
        }
        val tryingShizukuFeature = listOf(
            "shizuku_feature_direct_link",
            "shizuku_feature_wifi_join",
            ShellUserServer.PREF_SHIZUKU,
        ).any { values[it] == true }
        if (tryingShizukuFeature && values["shizuku_enabled"] != true && !isShizukuEnabledAndGranted()) {
            result.error("shizuku_disabled", "Enable Shizuku access in Settings first", null)
            return
        }
        if (values["root_enabled"] == true) {
            pending = result
            worker.execute {
                try {
                    check(probeRootLive(25L)) { "Root permission was not granted" }
                    invalidateRootCache(true)
                    prefs.edit().putBoolean("root_enabled", true).putString("root_status", "Permission verified · UID 0").apply()
                    onPrivilegedAccess()
                    val snapshot = read()
                    deliver { pending?.success(snapshot); pending = null }
                } catch (e: Exception) {
                    invalidateRootCache(false)
                    prefs.edit().putBoolean("root_enabled", false).putString("root_status", "Unavailable or denied").apply()
                    deliver { pending?.error("root_denied", e.message, null); pending = null }
                }
            }
            return
        }
        if (values["shizuku_enabled"] == true) {
            val running = try { Shizuku.pingBinder() } catch (_: Exception) { false }
            if (!running) {
                result.error("shizuku_stopped", "Start Shizuku, then enable access here", null)
                return
            }
            if (Shizuku.checkSelfPermission() != PackageManager.PERMISSION_GRANTED) {
                if (Shizuku.shouldShowRequestPermissionRationale()) {
                    result.error("shizuku_denied", "Allow Covey in Shizuku's authorized applications", null)
                    return
                }
                pending = result
                try {
                    Shizuku.requestPermission(713)
                } catch (e: Exception) {
                    pending = null
                    result.error("shizuku_denied", e.message, null)
                }
                return
            }
        }
        val editor = prefs.edit()
        for ((key, value) in values) {
            when (key) {
                "matte_items", "amoled_config", "circuit_config", "keyboard_decoration", "terminal_keyboard_config", "termux_keyboard_config", "tsnet_exit_node_id",
                "theme_pack", "hidden_modules", "agents_layout", "chat_stats_interval_ms", "chat_focus_mode", "chat_requests_panel",
                "terminal_browser_url", CoveySpeaker.PREF, ADDONS ->
                    editor.putString(key, value as String)
                "tsnet_socks5_port" ->
                    editor.putInt(key, (value as Number).toInt().coerceIn(1024, 65535))
                else -> editor.putBoolean(key, value as Boolean)
            }
        }
        if (values["root_enabled"] == false) editor.putString("root_status", "Disabled in Covey")
        editor.apply()
        if (KeepAwake.PREF in values) KeepAwake.settingChanged()
        worker.execute {
            if (values["shizuku_enabled"] == true) onPrivilegedAccess()
            val snapshot = read()
            deliver { result.success(snapshot) }
        }
    }

    companion object {
        const val PREFS_NAME = "covey-settings"

        /** The ids of the add-ons that are on, comma-separated. The app writes it at each change. */
        const val ADDONS = "addons_on"

        /** Whether an add-on is on; before the app told which are, all of them count as on. */
        fun hasAddon(context: Context, id: String): Boolean =
            prefs(context).getString(ADDONS, null)?.split(',')?.contains(id) ?: true

        @Volatile private var lastRootCheckMs: Long = 0L
        @Volatile private var lastRootResult: Boolean = false

        /** Opens Covey's shared app settings store. */
        fun prefs(context: Context): SharedPreferences =
            context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

        /** Live root check (`su -c id -u` == "0") with bounded wait and cleanup. */
        fun probeRootLive(timeoutSeconds: Long = 3L): Boolean {
            var child: Process? = null
            return try {
                child = ProcessBuilder("su", "-c", "id -u").start()
                if (!child.waitFor(timeoutSeconds, TimeUnit.SECONDS)) {
                    false
                } else {
                    val uid = child.inputStream.bufferedReader().use { it.readText().trim() }
                    child.exitValue() == 0 && uid == "0"
                }
            } catch (_: Exception) {
                false
            } finally {
                child?.destroyForcibly()
            }
        }

        fun invalidateRootCache(result: Boolean = false) {
            lastRootResult = result
            lastRootCheckMs = System.currentTimeMillis()
        }

        /** Verifies that root is enabled in settings and still live (cached up to 30 s unless forced). */
        fun isRootVerified(context: Context, forceRefresh: Boolean = false): Boolean {
            val p = prefs(context)
            if (!p.getBoolean("root_enabled", false)) {
                lastRootResult = false
                return false
            }
            val now = System.currentTimeMillis()
            if (!forceRefresh && lastRootCheckMs > 0 && (now - lastRootCheckMs) < 30_000L) {
                return lastRootResult
            }
            val ok = probeRootLive(3L)
            lastRootCheckMs = now
            lastRootResult = ok
            if (!ok) {
                p.edit()
                    .putBoolean("root_enabled", false)
                    .putString("root_status", "Root removed or denied (auto-disabled)")
                    .apply()
            } else {
                p.edit().putString("root_status", "Permission verified · UID 0").apply()
            }
            return ok
        }

        /** True when Shizuku is running and Covey currently holds its binder permission. */
        fun isShizukuGranted(): Boolean {
            val running = try { Shizuku.pingBinder() } catch (_: Exception) { false }
            if (!running) return false
            return try {
                Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED
            } catch (_: Exception) {
                false
            }
        }

        /** True when Shizuku is enabled in settings and currently granted. */
        fun isShizukuActive(context: Context, defaultEnabled: Boolean = false): Boolean {
            if (!prefs(context).getBoolean("shizuku_enabled", defaultEnabled)) return false
            return isShizukuGranted()
        }
    }
}
