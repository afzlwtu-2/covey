package com.afzaltahir.covey

import android.content.Context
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

    private fun pushOptions(state: File): FirebaseOptions? = runCatching {
        val status = JSONObject(File(state, "relay-status.json").readText())
        val push = status.optJSONObject("push") ?: return null
        FirebaseOptions.Builder()
            .setApplicationId(push.getString("app_id"))
            .setApiKey(push.getString("api_key"))
            .setProjectId(push.getString("project_id"))
            .setGcmSenderId(push.getString("sender_id"))
            .build()
    }.getOrNull()

    /** Initialises Firebase once from the relay's options; null until a relay offers them. */
    private fun firebase(context: Context): FirebaseApp? {
        FirebaseApp.getApps(context).firstOrNull { it.name == FirebaseApp.DEFAULT_APP_NAME }?.let { return it }
        val options = pushOptions(CoreRuntime.stateDir(context)) ?: return null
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

    /** A push wake: the agent reconnects its relays at once (STATE/wake/push). */
    fun wake(context: Context) {
        touch(CoreRuntime.stateDir(context), "push")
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
        // A high-priority message lets the app start its foreground service from the
        // background; when it already runs, the wake marker above is enough.
        BackgroundService.sync(applicationContext)
    }

    override fun onNewToken(token: String) {
        PushWake.save(this, token)
    }
}
