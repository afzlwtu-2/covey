package com.afzaltahir.covey

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.speech.RecognitionListener
import android.speech.RecognitionSupport
import android.speech.RecognitionSupportCallback
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import io.flutter.plugin.common.EventChannel

/**
 * Voice typing for the Terminal keyboard through Android's speech recognizer.
 * It prefers the on-device recognizer (Android 12+) so speech stays on the
 * phone when the device has an offline model, and streams partial results,
 * input level and the final text to Dart. Nothing is typed by itself: Dart
 * shows the text for review first.
 */
internal class SpeechTyping(private val activity: Activity) {
    private var recognizer: SpeechRecognizer? = null
    private var sink: EventChannel.EventSink? = null
    private val main = Handler(Looper.getMainLooper())
    private var generation = 0
    private val parakeet by lazy { ParakeetDictation(activity.applicationContext) { event -> emit(*event.map { it.key to it.value }.toTypedArray()) } }
    private var parakeetActive = false
    private val cloud by lazy { CloudDictation(activity.applicationContext) { event -> emit(*event.map { it.key to it.value }.toTypedArray()) } }
    private var cloudActive = false

    fun observe(events: EventChannel.EventSink?) {
        sink = events
    }

    private fun emit(vararg pairs: Pair<String, Any?>) {
        activity.runOnUiThread { sink?.success(mapOf(*pairs)) }
    }

    fun capabilities(): Map<String, Any?> = mapOf(
        "parakeet" to ParakeetModel.status(activity) + ("downloading" to parakeet.downloading),
        "available" to SpeechRecognizer.isRecognitionAvailable(activity),
        "on_device" to (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
            SpeechRecognizer.isOnDeviceRecognitionAvailable(activity)),
        "microphone" to (activity.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED),
    )

    /** Must run on the main thread, as SpeechRecognizer requires. */
    /** Whether recognized Urdu is converted to Roman Urdu before Dart sees it. */
    private var romanUrdu = false

    fun start(language: String?, preferOffline: Boolean, engine: String = "system", roman: Boolean = false): Map<String, Any?> {
        romanUrdu = roman
        if (engine == "cloud") {
            // Recorded here, transcribed by the chat's device (Gemini): Roman Urdu without an Urdu recognizer.
            stop(cancel = true)
            if (activity.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                return mapOf("ok" to false, "error" to "microphone")
            }
            cloudActive = true
            return cloud.start()
        }
        if (engine == "parakeet") {
            stop(cancel = true)
            if (activity.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                return mapOf("ok" to false, "error" to "microphone")
            }
            parakeetActive = true
            return parakeet.start()
        }
        return start(language, preferOffline, allowOnDevice = true)
    }

    /**
     * Roman Urdu: Android's offline Hindi recognizer when its language pack is installed
     * (spoken Hindi and Urdu are the same everyday language; RomanHindi.kt converts the
     * Devanagari), otherwise a recording for the chat's device to write down (Gemini or agy).
     * [mode] is "auto", "offline" (never record for the network) or "online" (always record).
     */
    fun startRoman(mode: String, done: (Map<String, Any?>) -> Unit) {
        if (mode == "online") {
            done(start(ROMAN_SPOKEN, true, engine = "cloud", roman = true)); return
        }
        packStatus(ROMAN_SPOKEN) { status ->
            when {
                status == "installed" -> {
                    romanUrdu = true
                    done(start(ROMAN_SPOKEN, true, allowOnDevice = true) + ("roman_engine" to "offline"))
                }
                mode == "offline" -> done(mapOf("ok" to false, "error" to "pack", "pack" to status))
                else -> done(start(ROMAN_SPOKEN, true, engine = "cloud", roman = true) + ("roman_engine" to "online"))
            }
        }
    }

    /**
     * Android's on-device pack for [language]: installed, pending (downloading), supported
     * (downloadable), unsupported, or unknown when the speech service does not say (Android 13+).
     */
    fun packStatus(language: String, done: (String) -> Unit) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU ||
            !SpeechRecognizer.isOnDeviceRecognitionAvailable(activity)
        ) {
            done("unsupported"); return
        }
        val probe = runCatching { SpeechRecognizer.createOnDeviceSpeechRecognizer(activity) }
            .getOrElse { done("unknown"); return }
        var answered = false
        fun answer(status: String) = main.post {
            if (answered) return@post
            answered = true
            runCatching { probe.destroy() }
            done(status)
        }
        main.postDelayed({ answer("unknown") }, PACK_CHECK_MS)
        runCatching {
            probe.checkRecognitionSupport(
                intent(language, true),
                activity.mainExecutor,
                object : RecognitionSupportCallback {
                    override fun onSupportResult(support: RecognitionSupport) {
                        fun has(list: List<String>) = list.any { sameLanguage(it, language) }
                        answer(
                            when {
                                has(support.installedOnDeviceLanguages) -> "installed"
                                has(support.pendingOnDeviceLanguages) -> "pending"
                                has(support.supportedOnDeviceLanguages) -> "supported"
                                else -> "unsupported"
                            },
                        )
                    }
                    override fun onError(error: Int) {
                        answer("unknown")
                    }
                },
            )
        }.onFailure { answer("unknown") }
    }

    /** Asks the speech service to download the offline pack (it shows its own progress and may wait for Wi-Fi). */
    fun packDownload(language: String): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU ||
            !SpeechRecognizer.isOnDeviceRecognitionAvailable(activity)
        ) {
            return false
        }
        val r = runCatching { SpeechRecognizer.createOnDeviceSpeechRecognizer(activity) }.getOrNull() ?: return false
        val ok = runCatching { r.triggerModelDownload(intent(language, true)) }.isSuccess
        // The request is delivered over the service binding: keep it open for a moment.
        main.postDelayed({ runCatching { r.destroy() } }, 10_000)
        return ok
    }

    fun transcribeWavForDebug(path: String): Map<String, Any?> = parakeet.transcribeWav(path)

    fun model(action: String): Map<String, Any?> {
        when (action) {
            "download" -> parakeet.download()
            "cancel" -> parakeet.cancelDownload()
            "delete" -> parakeet.delete()
        }
        return ParakeetModel.status(activity) + ("downloading" to parakeet.downloading)
    }

    private fun start(language: String?, preferOffline: Boolean, allowOnDevice: Boolean): Map<String, Any?> {
        stop(cancel = true)
        if (activity.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            return mapOf("ok" to false, "error" to "microphone")
        }
        val onDevice = allowOnDevice && preferOffline && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
            SpeechRecognizer.isOnDeviceRecognitionAvailable(activity)
        val engine = when {
            onDevice -> SpeechRecognizer.createOnDeviceSpeechRecognizer(activity)
            SpeechRecognizer.isRecognitionAvailable(activity) -> SpeechRecognizer.createSpeechRecognizer(activity)
            else -> return mapOf("ok" to false, "error" to "unavailable")
        }
        recognizer = engine
        val owner = ++generation
        var ready = false
        engine.setRecognitionListener(object : RecognitionListener {
            override fun onReadyForSpeech(params: Bundle?) {
                ready = true
                emit("type" to "ready", "on_device" to onDevice)
            }
            override fun onBeginningOfSpeech() = emit("type" to "speaking")
            override fun onRmsChanged(rmsdB: Float) = emit("type" to "level", "level" to rmsdB.toDouble())
            override fun onBufferReceived(buffer: ByteArray?) {}
            override fun onEndOfSpeech() = emit("type" to "processing")
            override fun onError(error: Int) {
                if (onDevice && owner == generation && error in LANGUAGE_ERRORS &&
                    SpeechRecognizer.isRecognitionAvailable(activity)) {
                    // No offline pack for this language (Urdu on many phones): ask Android to
                    // fetch one for next time and listen with the regular speech service now.
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                        runCatching { engine.triggerModelDownload(intent(language, preferOffline)) }
                    }
                    main.post {
                        if (owner != generation) return@post
                        val retry = start(language, preferOffline, allowOnDevice = false)
                        emit("type" to "fallback", "ok" to (retry["ok"] == true), "reason" to "language")
                    }
                    return
                }
                emit("type" to "error", "code" to error, "message" to describe(error))
                release()
            }
            override fun onResults(results: Bundle?) {
                emit("type" to "final", "text" to shown(best(results)))
                release()
            }
            override fun onPartialResults(partialResults: Bundle?) =
                emit("type" to "partial", "text" to shown(best(partialResults)))
            override fun onEvent(eventType: Int, params: Bundle?) {}
        })
        engine.startListening(intent(language, preferOffline))
        if (onDevice) {
            // An advertised on-device service can fail to bind without reporting
            // an error; fall back to the regular speech service instead of waiting.
            main.postDelayed({
                if (owner == generation && !ready && recognizer === engine &&
                    SpeechRecognizer.isRecognitionAvailable(activity)) {
                    val retry = start(language, preferOffline, allowOnDevice = false)
                    emit("type" to "fallback", "ok" to (retry["ok"] == true))
                }
            }, ON_DEVICE_READY_MS)
        }
        return mapOf("ok" to true, "on_device" to onDevice)
    }

    private fun intent(language: String?, preferOffline: Boolean): Intent {
        val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH)
            .putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            .putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
            .putExtra(RecognizerIntent.EXTRA_MAX_RESULTS, 1)
            .putExtra(RecognizerIntent.EXTRA_PREFER_OFFLINE, preferOffline)
            .putExtra(RecognizerIntent.EXTRA_CALLING_PACKAGE, activity.packageName)
        if (!language.isNullOrBlank()) intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE, language)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            // Keep listening through short pauses while dictating a command.
            intent.putExtra(RecognizerIntent.EXTRA_SEGMENTED_SESSION, false)
        }
        return intent
    }

    /** Stop finishes with the text heard so far; cancel discards it. */
    fun stop(cancel: Boolean) {
        if (cloudActive) {
            cloud.stop(cancel)
            if (cancel) cloudActive = false
        }
        if (parakeetActive) {
            parakeet.stop(cancel)
            if (cancel) parakeetActive = false
        }
        val engine = recognizer ?: return
        if (cancel) {
            runCatching { engine.cancel() }
            release()
        } else {
            runCatching { engine.stopListening() }
        }
    }

    private fun release() {
        generation++
        recognizer?.let { runCatching { it.destroy() } }
        recognizer = null
    }

    companion object {
        private const val ON_DEVICE_READY_MS = 3_500L
        private const val PACK_CHECK_MS = 3_000L
        /** Roman Urdu is heard with the Hindi recognizer: the spoken language is shared. */
        const val ROMAN_SPOKEN = "hi-IN"

        fun sameLanguage(a: String, b: String): Boolean {
            val x = a.lowercase().replace('_', '-')
            val y = b.lowercase().replace('_', '-')
            return x == y || x == y.substringBefore('-') || y == x.substringBefore('-')
        }
        /** The on-device recognizer has no model for the language asked for. */
        private val LANGUAGE_ERRORS = setOf(
            SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED,
            SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE,
        )
    }

    /** Urdu script (ur-PK) and Devanagari (hi-IN) both become Roman Urdu. */
    private fun shown(text: String) = if (romanUrdu) RomanHindi.convert(RomanUrdu.convert(text)) else text

    private fun best(bundle: Bundle?): String =
        bundle?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull().orEmpty()

    private fun describe(error: Int): String = when (error) {
        SpeechRecognizer.ERROR_NO_MATCH, SpeechRecognizer.ERROR_SPEECH_TIMEOUT -> "No speech was recognized. Try again."
        SpeechRecognizer.ERROR_AUDIO -> "The microphone could not be read."
        SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS -> "Allow microphone access to use voice typing."
        SpeechRecognizer.ERROR_NETWORK, SpeechRecognizer.ERROR_NETWORK_TIMEOUT ->
            "The speech service needs a network connection. Download an offline speech language in Android settings to type without one."
        SpeechRecognizer.ERROR_RECOGNIZER_BUSY -> "The speech service is busy. Try again."
        SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED, SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE ->
            "This language is not available offline. Choose another language or allow online recognition."
        else -> "Voice typing stopped (error $error)."
    }
}
