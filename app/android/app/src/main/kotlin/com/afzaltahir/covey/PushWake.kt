package com.afzaltahir.covey

import android.content.Context
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.util.Log
import com.google.firebase.FirebaseApp
import com.google.firebase.FirebaseOptions
import com.google.firebase.messaging.FirebaseMessaging
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import org.json.JSONObject
import java.io.File

/**
 * Wake on demand: gives the agent this phone's push token and turns push wakes into agent
 * wakes. Firebase is configured at runtime from the options the owner's relay announces
 * (relay-status.json "push"), so builds carry no google-services.json, and a phone without
 * Google Play services or without such a relay simply stays always online.
 */
internal object PushWake {
    private const val TAG = "Covey.Push"
    @Volatile private var refreshing = false

    /**
     * The Firebase app ID for this package. "app_ids" maps package names to IDs, so one
     * relay can wake both com.termux and older com.afzaltahir.covey installs; "app_id"
     * is the fallback.
     */
    internal fun appId(push: JSONObject, packageName: String): String =
        push.optJSONObject("app_ids")?.optString(packageName)?.takeIf { it.isNotEmpty() }
            ?: push.getString("app_id")

    private fun pushOptions(state: File, packageName: String): FirebaseOptions? = runCatching {
        val status = JSONObject(File(state, "relay-status.json").readText())
        val push = status.optJSONObject("push") ?: return null
        FirebaseOptions.Builder()
            .setApplicationId(appId(push, packageName))
            .setApiKey(push.getString("api_key"))
            .setProjectId(push.getString("project_id"))
            .setGcmSenderId(push.getString("sender_id"))
            .build()
    }.getOrNull()

    /** Initialises Firebase once from the relay's options; null until a relay offers them. */
    private fun firebase(context: Context): FirebaseApp? {
        FirebaseApp.getApps(context).firstOrNull { it.name == FirebaseApp.DEFAULT_APP_NAME }?.let { return it }
        val options = pushOptions(CoreRuntime.stateDir(context), context.packageName) ?: return null
        return runCatching { FirebaseApp.initializeApp(context, options) }
            .onFailure { Log.w(TAG, "Firebase setup failed", it) }
            .getOrNull()
    }

    /**
     * Fetches the push token and hands it to the agent. Called when the background service
     * starts; the relay's options appear in relay-status.json once the agent has connected,
     * so this retries for a few minutes.
     */
    fun refresh(context: Context) {
        if (refreshing) return
        refreshing = true
        val app = context.applicationContext
        Thread {
            try {
                repeat(12) {
                    if (firebase(app) != null) {
                        FirebaseMessaging.getInstance().token
                            .addOnSuccessListener { save(app, it) }
                            .addOnFailureListener { Log.w(TAG, "No push token (Google Play services?)", it) }
                        return@Thread
                    }
                    Thread.sleep(15_000)
                }
            } catch (_: InterruptedException) {
            } finally {
                refreshing = false
            }
        }.apply { isDaemon = true; name = "covey-push" }.start()
    }

    /** Saves the token where the agent reads it (STATE/push/token) and tells the agent. */
    fun save(context: Context, token: String) {
        val state = CoreRuntime.stateDir(context)
        val file = File(state, "push/token")
        if (runCatching { file.readText() }.getOrNull() == token) return
        runCatching {
            file.parentFile?.mkdirs()
            val tmp = File(file.parentFile, "token.tmp")
            tmp.writeText(token)
            android.system.Os.chmod(tmp.path, 0b110000000)
            if (!tmp.renameTo(file)) error("rename")
            touch(state, "relay")
            Log.i(TAG, "push token registered with the agent")
        }.onFailure { Log.w(TAG, "could not save the push token", it) }
    }

    /** Whether this device has a registered FCM push token and a relay that can wake it. */
    fun isWakeReady(context: Context): Boolean = isWakeReady(CoreRuntime.stateDir(context))

    internal fun isWakeReady(state: File): Boolean = runCatching {
        val token = File(state, "push/token").readText().trim()
        if (token.isEmpty()) return false
        val text = File(state, "relay-status.json").readText()
        val parsed = runCatching {
            val status = JSONObject(text)
            val push = status.optJSONObject("push") ?: return@runCatching null
            status.optBoolean("push_registered", false) &&
                push.optString("project_id").isNotEmpty() &&
                push.optString("api_key").isNotEmpty()
        }.getOrNull()
        if (parsed != null) return parsed
        val compact = text.replace(Regex("\\s+"), "")
        compact.contains("\"push_registered\":true") &&
            compact.contains("\"push\":{") &&
            Regex("\"project_id\":\"[^\"]+\"").containsMatchIn(compact) &&
            Regex("\"api_key\":\"[^\"]+\"").containsMatchIn(compact)
    }.getOrDefault(false)

    /** A push wake: the agent reconnects its relays at once (STATE/wake/push). */
    fun wake(context: Context) {
        holdUntilConnected(context)
        touch(CoreRuntime.stateDir(context), "push")
    }

    // Firebase releases its wake lock as soon as onMessageReceived returns, and a phone in
    // deep Doze suspends about a second later: too soon for the agent to resolve the relay
    // and finish its TLS and WebSocket dial (seen on the Vivo, 2026-12-08). The lock lasts
    // until the agent reports a relay connection, plus time for its parked connections.
    private const val HOLD_MS = 30_000L
    private const val AFTER_CONNECT_MS = 5_000L
    @Volatile private var appContext: Context? = null
    private var lock: PowerManager.WakeLock? = null
    private val main by lazy { Handler(Looper.getMainLooper()) }
    private val release = Runnable { synchronized(this) { lock?.takeIf { it.isHeld }?.release() } }

    private fun holdUntilConnected(context: Context) {
        appContext = context.applicationContext
        synchronized(this) {
            val l = lock ?: context.applicationContext.getSystemService(PowerManager::class.java)
                .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "covey:push-wake")
                .also { it.setReferenceCounted(false); lock = it }
            main.removeCallbacks(release)
            l.acquire(HOLD_MS)
        }
    }

    /** The agent printed {"relay_connected":…}; ends a push wake lock shortly after. */
    fun relayConnected() {
        appContext?.let { BackgroundService.onRelayConnected(it) }
        synchronized(this) {
            if (lock?.isHeld != true) return
            main.removeCallbacks(release)
            main.postDelayed(release, AFTER_CONNECT_MS)
        }
    }

    private fun touch(state: File, name: String) {
        runCatching {
            val dir = File(state, "wake/$name")
            dir.mkdirs()
            File(dir, "changed").writeText(System.currentTimeMillis().toString())
        }
    }
}

/** Receives push wakes and token changes from Firebase Cloud Messaging. */
class CoveyPushService : FirebaseMessagingService() {
    override fun onMessageReceived(message: RemoteMessage) {
        if (message.data["w"] != "1") return
        Log.i("Covey.Push", "wake (priority ${message.priority})")
        PushWake.wake(this)
        // A high-priority message lets the app start its foreground service from deep Doze;
        // when it already runs, the wake marker above wakes the relay listener at once.
        BackgroundService.wakeForPush(applicationContext)
    }

    override fun onNewToken(token: String) {
        PushWake.save(this, token)
    }
}
