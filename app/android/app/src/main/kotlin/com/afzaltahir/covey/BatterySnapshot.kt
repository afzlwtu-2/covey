package com.afzaltahir.covey

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.BatteryManager
import android.os.Build
import android.util.AtomicFile
import java.io.File
import org.json.JSONObject

/** Observes Android's existing battery broadcast and exposes it to the native Covey agent. */
internal class BatterySnapshot(context: Context) {
    private val file = AtomicFile(File(CoreRuntime.stateDir(context), "battery.json"))
    private var written: String? = null

    init {
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(context: Context, intent: Intent) = publish(intent)
        }
        val filter = IntentFilter(Intent.ACTION_BATTERY_CHANGED)
        val initial = if (Build.VERSION.SDK_INT >= 33) {
            context.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            context.registerReceiver(receiver, filter)
        }
        publish(initial)
    }

    private fun publish(intent: Intent?) {
        val json = status(intent)?.let { JSONObject(it).toString() } ?: "null"
        if (json == written) return
        val stream = try {
            file.startWrite()
        } catch (error: java.io.IOException) {
            android.util.Log.w("Covey.Battery", "Could not open battery snapshot", error)
            return
        }
        try {
            stream.write(json.toByteArray())
            file.finishWrite(stream)
            written = json
        } catch (error: java.io.IOException) {
            file.failWrite(stream)
            android.util.Log.w("Covey.Battery", "Could not write battery snapshot", error)
        }
    }

    companion object {
        fun status(intent: Intent?): Map<String, Any>? {
            if (intent?.getBooleanExtra(BatteryManager.EXTRA_PRESENT, false) != true) return null
            val level = intent.getIntExtra(BatteryManager.EXTRA_LEVEL, -1)
            val scale = intent.getIntExtra(BatteryManager.EXTRA_SCALE, 0)
            if (scale <= 0 || level !in 0..scale) return null
            val charging = intent.getIntExtra(BatteryManager.EXTRA_STATUS, -1) ==
                BatteryManager.BATTERY_STATUS_CHARGING
            return mapOf(
                "percent" to (level * 100L / scale).toInt(),
                "charging" to charging,
                // AC, USB, wireless or dock power, also when full or held by a charge limit.
                "plugged" to (charging || intent.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) != 0),
            )
        }
    }
}
