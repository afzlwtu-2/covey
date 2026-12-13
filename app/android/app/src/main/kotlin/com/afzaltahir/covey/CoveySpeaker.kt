package com.afzaltahir.covey

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.os.Handler
import android.os.Looper
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import android.util.Log
import org.json.JSONObject
import java.util.Locale

/**
 * Reads text aloud for Covey with Android's text-to-speech: agent chat progress, questions and
 * summaries (Agents tab, Live mode) and agents' `speak` requests. English uses a US voice, Roman Urdu the Indian
 * English voice (it pronounces romanised Urdu naturally), Urdu script the Urdu voice when the
 * engine has one; "auto" picks per text. The owner's choices are the `read_aloud_config`
 * setting (JSON: chats, language, rate).
 */
object CoveySpeaker {
    const val PREF = "read_aloud_config"
    private const val TAG = "CoveySpeaker"

    data class Config(val chats: Boolean, val language: String, val rate: Float)

    fun config(context: Context): Config {
        val raw = context.getSharedPreferences("covey-settings", Context.MODE_PRIVATE).getString(PREF, "") ?: ""
        val j = runCatching { JSONObject(raw) }.getOrNull() ?: JSONObject()
        return Config(
            chats = j.optBoolean("chats", false),
            language = j.optString("language", "auto").ifBlank { "auto" },
            rate = j.optDouble("rate", 1.0).toFloat().coerceIn(0.5f, 2f),
        )
    }

    private val main = Handler(Looper.getMainLooper())
    private var tts: TextToSpeech? = null
    private var ready = false
    private var failed = false
    private val pending = ArrayList<Triple<String, String, Boolean>>()
    private val waiting = ArrayList<(Map<String, Any?>) -> Unit>()
    private var focus: AudioFocusRequest? = null
    /** Utterances queued or speaking (flushed ones report onStop later, so IDs, not a count). */
    private val active = HashSet<String>()
    private var seq = 0
    private lateinit var app: Context

    private val attributes: AudioAttributes = AudioAttributes.Builder()
        .setUsage(AudioAttributes.USAGE_ASSISTANT)
        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
        .build()

    private fun engine(context: Context): TextToSpeech? {
        tts?.let { return it }
        if (failed) return null
        app = context.applicationContext
        val created = TextToSpeech(app) { status ->
            main.post {
                if (status == TextToSpeech.SUCCESS) {
                    ready = true
                    tts?.setAudioAttributes(attributes)
                    val todo = ArrayList(pending)
                    pending.clear()
                    todo.forEach { (text, lang, flush) -> say(text, lang, flush) }
                } else {
                    failed = true
                    Log.w(TAG, "text-to-speech failed to start ($status)")
                    pending.clear()
                    tts = null
                }
                val calls = ArrayList(waiting)
                waiting.clear()
                calls.forEach { it(statusNow()) }
            }
        }
        created.setOnUtteranceProgressListener(object : UtteranceProgressListener() {
            override fun onStart(utteranceId: String?) {}
            override fun onDone(utteranceId: String?) {
                main.post { finished(utteranceId) }
            }
            @Deprecated("Deprecated in Java")
            override fun onError(utteranceId: String?) {
                main.post { finished(utteranceId) }
            }
            override fun onStop(utteranceId: String?, interrupted: Boolean) {
                main.post { finished(utteranceId) }
            }
        })
        tts = created
        return created
    }

    /**
     * Speaks [text]. [language] is "en", "roman", "ur" or "auto" (null: the owner's setting);
     * [flush] drops what is still queued (a newer summary replaces an older one).
     */
    fun speak(context: Context, text: String, language: String? = null, flush: Boolean = false) {
        val clean = text.trim()
        if (clean.isEmpty()) return
        val lang = language ?: config(context).language
        main.post {
            val e = engine(context) ?: return@post
            if (!ready) {
                pending.add(Triple(clean, lang, flush))
                return@post
            }
            e.setSpeechRate(config(context).rate)
            say(clean, lang, flush)
        }
    }

    private fun say(text: String, language: String, flush: Boolean) {
        val e = tts ?: return
        val kind = if (language == "auto") detect(text) else language
        e.language = locale(e, kind)
        if (flush) active.clear()
        holdFocus()
        val max = TextToSpeech.getMaxSpeechInputLength()
        val parts = speechChunks(text, max)
        parts.forEachIndexed { i, part ->
            val id = "covey-${++seq}"
            active.add(id)
            val result = e.speak(part, if (flush && i == 0) TextToSpeech.QUEUE_FLUSH else TextToSpeech.QUEUE_ADD, null, id)
            if (result == TextToSpeech.ERROR) active.remove(id)
        }
        if (active.isEmpty()) releaseFocus()
    }

    private fun speechChunks(text: String, limit: Int) = sequence {
        var start = 0
        while (start < text.length) {
            var end = minOf(start + limit, text.length)
            if (end < text.length) {
                val space = text.lastIndexOf(' ', end)
                if (space > start) end = space
                else if (text[end].isLowSurrogate()) end--
            }
            yield(text.substring(start, end))
            start = end
            while (start < text.length && text[start].isWhitespace()) start++
        }
    }

    fun stop() = main.post {
        pending.clear()
        tts?.stop()
        active.clear()
        releaseFocus()
    }

    /** Whether Covey is still talking or has speech waiting (Live mode listens after it). Main thread. */
    fun busy(): Boolean = pending.isNotEmpty() || active.isNotEmpty()

    private fun finished(id: String?) {
        if (id != null) active.remove(id)
        if (active.isEmpty()) releaseFocus()
    }

    /** Ducks music while Covey talks. */
    private fun holdFocus() {
        if (focus != null) return
        val am = app.getSystemService(AudioManager::class.java) ?: return
        val req = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_MAY_DUCK)
            .setAudioAttributes(attributes)
            .build()
        if (am.requestAudioFocus(req) == AudioManager.AUDIOFOCUS_REQUEST_GRANTED) focus = req
    }

    private fun releaseFocus() {
        val req = focus ?: return
        focus = null
        app.getSystemService(AudioManager::class.java)?.abandonAudioFocusRequest(req)
    }

    /** What the engine can read: its name and which of Covey's voices it has. */
    fun status(context: Context, done: (Map<String, Any?>) -> Unit) = main.post {
        val e = engine(context)
        when {
            e == null -> done(statusNow())
            ready -> done(statusNow())
            else -> {
                waiting.add(done)
                main.postDelayed({
                    if (waiting.remove(done)) done(statusNow())
                }, 4_000)
            }
        }
    }

    private fun statusNow(): Map<String, Any?> {
        val e = tts
        if (e == null || !ready) return mapOf("available" to false, "starting" to (e != null))
        fun has(l: Locale) = e.isLanguageAvailable(l) >= TextToSpeech.LANG_AVAILABLE
        return mapOf(
            "available" to true,
            "engine" to (e.defaultEngine ?: ""),
            "english" to has(Locale.US),
            "roman" to has(Locale("en", "IN")),
            "urdu" to has(Locale("ur", "PK")),
        )
    }

    private fun locale(e: TextToSpeech, kind: String): Locale {
        val chain = when (kind) {
            "ur" -> listOf(Locale("ur", "PK"), Locale("en", "IN"), Locale.US)
            "roman" -> listOf(Locale("en", "IN"), Locale.US)
            else -> listOf(Locale.US, Locale.ENGLISH)
        }
        return chain.firstOrNull { e.isLanguageAvailable(it) >= TextToSpeech.LANG_AVAILABLE } ?: Locale.getDefault()
    }

    private val urduScript = Regex("[؀-ۿ]")
    private val romanWords = setOf(
        "hai", "hain", "ka", "ki", "ke", "ko", "se", "mein", "nahi", "nahin", "kya", "aur",
        "bhi", "ye", "yeh", "wo", "woh", "kar", "karo", "karna", "karta", "kiya", "raha",
        "rahi", "rahe", "gaya", "gayi", "hoga", "tha", "thi", "abhi", "phir", "sab", "kuch",
        "bohat", "bahut", "theek", "thik", "kaam", "chalo", "lekin", "agar", "toh", "ne",
        "wala", "wali", "hua", "hui", "diya", "liya", "sakta", "sakti", "chahiye", "mujhe",
        "tum", "aap", "hum", "apna", "apni", "yahan", "wahan", "kyun", "kaise", "kitna",
        "acha", "accha", "jab", "tab", "ab", "liye", "saath", "par", "pe", "hoon", "hu",
    )

    /** "ur" for Urdu script, "roman" when enough words are common Roman Urdu, else "en". */
    fun detect(text: String): String {
        if (urduScript.containsMatchIn(text)) return "ur"
        val words = Regex("[A-Za-z']+").findAll(text.lowercase()).map { it.value }.toList()
        if (words.isEmpty()) return "en"
        val roman = words.count { it in romanWords }
        return if (roman >= 2 && roman * 5 >= words.size) "roman" else "en"
    }
}
