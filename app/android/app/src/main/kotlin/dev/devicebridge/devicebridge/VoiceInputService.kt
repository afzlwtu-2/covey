package dev.devicebridge.devicebridge

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.graphics.Typeface
import android.inputmethodservice.InputMethodService
import android.os.Build
import android.os.Bundle
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.view.inputmethod.EditorInfo
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView

/**
 * DeviceBridge Voice: a voice-only keyboard for any app. Switching to it starts
 * listening; Urdu speech is typed as Roman Urdu (or English as spoken), then the
 * user can speak again or return to their usual keyboard.
 */
class VoiceInputService : InputMethodService() {
    private var recognizer: SpeechRecognizer? = null
    private lateinit var status: TextView
    private lateinit var preview: TextView
    private lateinit var modeButton: Button
    private lateinit var micButton: Button
    private var listening = false

    private val prefs by lazy { getSharedPreferences("devicebridge-voice-keyboard", Context.MODE_PRIVATE) }
    private var romanUrdu: Boolean
        get() = prefs.getBoolean("roman_urdu", true)
        set(value) = prefs.edit().putBoolean("roman_urdu", value).apply()

    private fun dp(value: Int) = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, value.toFloat(), resources.displayMetrics).toInt()

    override fun onCreateInputView(): View {
        val ink = Color.parseColor("#1B1E14")
        val cream = Color.parseColor("#F7F3DD")
        val olive = Color.parseColor("#4E5C1F")
        status = TextView(this).apply {
            setTextColor(ink); textSize = 15f; typeface = Typeface.DEFAULT_BOLD
        }
        preview = TextView(this).apply {
            setTextColor(ink); textSize = 17f; minLines = 2; maxLines = 4
            setPadding(0, dp(6), 0, dp(6))
        }
        fun button(label: String, onClick: () -> Unit) = Button(this).apply {
            text = label; isAllCaps = false; setOnClickListener { onClick() }
        }
        modeButton = button("") { romanUrdu = !romanUrdu; updateMode(); restart() }
        micButton = button("Speak") { if (listening) recognizer?.stopListening() else restart() }
        micButton.setTextColor(cream)
        micButton.setBackgroundColor(olive)
        val keyboard = button("⌨ Keyboard") { stopListening(); switchBack() }
        val delete = button("⌫") { currentInputConnection?.deleteSurroundingText(1, 0) }
        val enter = button("↵") { sendEnter() }
        val row = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            val weight = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply { marginEnd = dp(6) }
            addView(modeButton, weight)
            addView(micButton, LinearLayout.LayoutParams(weight))
            addView(delete, LinearLayout.LayoutParams(dp(56), LinearLayout.LayoutParams.WRAP_CONTENT).apply { marginEnd = dp(6) })
            addView(enter, LinearLayout.LayoutParams(dp(56), LinearLayout.LayoutParams.WRAP_CONTENT).apply { marginEnd = dp(6) })
            addView(keyboard, LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT))
        }
        updateMode()
        return LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(cream)
            setPadding(dp(14), dp(10), dp(14), dp(12))
            addView(status)
            addView(preview)
            addView(row)
        }
    }

    private fun updateMode() {
        // LRM keeps the arrow pointing from Urdu to Roman in an LTR layout.
        modeButton.text = if (romanUrdu) "\u200Eاردو → Roman" else "English"
    }

    override fun onStartInputView(info: EditorInfo?, restarting: Boolean) {
        super.onStartInputView(info, restarting)
        restart()
    }

    override fun onFinishInputView(finishingInput: Boolean) {
        stopListening()
        super.onFinishInputView(finishingInput)
    }

    override fun onDestroy() {
        stopListening()
        super.onDestroy()
    }

    private fun stopListening() {
        recognizer?.let { runCatching { it.cancel() }; runCatching { it.destroy() } }
        recognizer = null
        listening = false
    }

    private fun switchBack() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P && switchToPreviousInputMethod()) return
        (getSystemService(INPUT_METHOD_SERVICE) as android.view.inputmethod.InputMethodManager).showInputMethodPicker()
    }

    private fun sendEnter() {
        val ic = currentInputConnection ?: return
        val options = currentInputEditorInfo?.imeOptions ?: 0
        val action = options and EditorInfo.IME_MASK_ACTION
        // Multi-line fields set NO_ENTER_ACTION: Enter must add a line there.
        val runsAction = (options and EditorInfo.IME_FLAG_NO_ENTER_ACTION) == 0 &&
            action != EditorInfo.IME_ACTION_NONE && action != EditorInfo.IME_ACTION_UNSPECIFIED
        if (runsAction) ic.performEditorAction(action) else ic.commitText("\n", 1)
    }

    private fun restart() {
        stopListening()
        if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            status.text = "Allow the microphone in DeviceBridge (Settings → Permissions)."
            return
        }
        if (!SpeechRecognizer.isRecognitionAvailable(this)) {
            status.text = "No speech service is installed. Install or enable Google Speech Services."
            return
        }
        val engine = SpeechRecognizer.createSpeechRecognizer(this)
        recognizer = engine
        val roman = romanUrdu
        fun shown(text: String) = if (roman) RomanUrdu.convert(text) else text
        engine.setRecognitionListener(object : RecognitionListener {
            override fun onReadyForSpeech(params: Bundle?) {
                listening = true
                status.text = if (roman) "Listening · speak Urdu" else "Listening · speak English"
                micButton.text = "Done"
            }
            override fun onBeginningOfSpeech() {}
            override fun onRmsChanged(rmsdB: Float) {}
            override fun onBufferReceived(buffer: ByteArray?) {}
            override fun onEndOfSpeech() {
                status.text = "Recognizing…"
            }
            override fun onError(error: Int) {
                listening = false
                micButton.text = "Speak"
                status.text = when (error) {
                    SpeechRecognizer.ERROR_NO_MATCH, SpeechRecognizer.ERROR_SPEECH_TIMEOUT -> "Nothing heard. Tap Speak."
                    SpeechRecognizer.ERROR_NETWORK, SpeechRecognizer.ERROR_NETWORK_TIMEOUT ->
                        "The speech service needs a connection, or download Urdu for offline speech in Android settings."
                    SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED, SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE ->
                        "This speech service has no Urdu. Install Urdu speech in Google Speech Services settings."
                    else -> "Voice typing stopped ($error). Tap Speak."
                }
            }
            override fun onResults(results: Bundle?) {
                listening = false
                micButton.text = "Speak"
                val text = shown(results?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull().orEmpty()).trim()
                if (text.isNotEmpty()) {
                    currentInputConnection?.commitText("$text ", 1)
                    preview.text = text
                    status.text = "Typed. Tap Speak to continue."
                } else {
                    status.text = "Nothing heard. Tap Speak."
                }
            }
            override fun onPartialResults(partialResults: Bundle?) {
                preview.text = shown(partialResults?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull().orEmpty())
            }
            override fun onEvent(eventType: Int, params: Bundle?) {}
        })
        preview.text = ""
        status.text = "Starting…"
        val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH)
            .putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            .putExtra(RecognizerIntent.EXTRA_LANGUAGE, if (roman) "ur-PK" else "en-US")
            .putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
            .putExtra(RecognizerIntent.EXTRA_CALLING_PACKAGE, packageName)
        engine.startListening(intent)
    }
}
