package dev.devicebridge.devicebridge

import android.annotation.SuppressLint
import android.content.Context
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.StatFs
import org.json.JSONObject
import org.tensorflow.lite.DataType
import org.tensorflow.lite.Interpreter
import java.io.Closeable
import java.io.File
import java.io.FileOutputStream
import java.io.RandomAccessFile
import java.net.HttpURLConnection
import java.net.URL
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.ln
import kotlin.math.log10
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sin
import kotlin.math.sqrt

/**
 * On-device speech-to-text with NVIDIA Parakeet TDT 0.6B v3 (CC-BY-4.0 weights) in Google's
 * int8 LiteRT conversion. The graph takes 5 s of 16 kHz audio as NeMo log-mel features
 * (`encode`), then a token-and-duration transducer loop runs over its stateless `decode` and
 * stateful `decode_1` signatures. The algorithm follows the Apache-2.0 TDT decoder of
 * Google AI Edge's LiteRT samples; the code here is DeviceBridge's own.
 */
internal object ParakeetModel {
    const val ID = "parakeet-tdt-0.6b-v3"
    const val MODEL_FILE = "parakeet_tdt_0.6b_v3_5s_i8_stateful.tflite"
    const val TOKENIZER_FILE = "tokenizer.json"
    const val MODEL_SIZE = 614_261_072L
    // Pinned after verifying the upstream LFS SHA-256 334745b8…d16b and bd321b09…be91 once.
    const val MODEL_XXH64 = "64f09d955dd63628"
    const val TOKENIZER_XXH64 = "fa5f7b12455a5785"
    private const val MODEL_URL = "https://huggingface.co/litert-community/parakeet-tdt-0.6b-v3/resolve/" +
        "50dae0cb8c7b39dda477966eff7150cd7fe206ae/$MODEL_FILE"
    private const val TOKENIZER_URL = "https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3/resolve/" +
        "541d1f99c6b0c3cd0b11a95167540bb8edefd82b/$TOKENIZER_FILE"
    private val ALLOWED_HOSTS = Regex("""^(huggingface\.co|[a-z0-9.-]+\.(hf\.co|huggingface\.co|xethub\.hf\.co))$""")

    fun dir(context: Context) = File(context.filesDir, "speech/$ID")
    fun modelFile(context: Context) = File(dir(context), MODEL_FILE)
    fun tokenizerFile(context: Context) = File(dir(context), TOKENIZER_FILE)
    private fun marker(context: Context) = File(dir(context), "verified")

    fun installed(context: Context): Boolean =
        modelFile(context).length() == MODEL_SIZE && tokenizerFile(context).isFile &&
            runCatching { marker(context).readText() }.getOrNull() == "$MODEL_XXH64 $TOKENIZER_XXH64"

    fun status(context: Context): Map<String, Any?> = mapOf(
        "id" to ID,
        "installed" to installed(context),
        "size" to MODEL_SIZE,
        "partial" to (File(dir(context), "$MODEL_FILE.part").length()),
    )

    fun delete(context: Context) {
        dir(context).deleteRecursively()
    }

    /** Downloads (resuming a partial file), verifies with XXH64 and installs atomically. */
    fun download(context: Context, progress: (Long, Long) -> Unit, cancelled: () -> Boolean) {
        val dir = dir(context).apply { mkdirs() }
        val needed = MODEL_SIZE + 64L * 1024 * 1024 - File(dir, "$MODEL_FILE.part").length()
        check(StatFs(dir.path).availableBytes > needed) {
            "Not enough free space: the speech model needs about ${MODEL_SIZE / (1024 * 1024) + 64} MiB."
        }
        marker(context).delete()
        val tokenizer = fetch(TOKENIZER_URL, File(dir, "$TOKENIZER_FILE.part"), null, cancelled) { _, _ -> }
        verify(context, tokenizer, TOKENIZER_XXH64)
        check(tokenizer.renameTo(tokenizerFile(context))) { "Could not install the tokenizer." }
        val model = fetch(MODEL_URL, File(dir, "$MODEL_FILE.part"), MODEL_SIZE, cancelled, progress)
        verify(context, model, MODEL_XXH64)
        check(model.renameTo(modelFile(context))) { "Could not install the speech model." }
        marker(context).writeText("$MODEL_XXH64 $TOKENIZER_XXH64")
    }

    private fun verify(context: Context, file: File, expected: String) {
        val cli = GoBinaryManager.bundled(context, "cli")
        val process = ProcessBuilder(cli.path, "--state", File(context.filesDir, "devicebridge").path, "checksum", file.path)
            .redirectErrorStream(true).start()
        val output = process.inputStream.bufferedReader().use { it.readText() }
        check(process.waitFor() == 0) { "XXH64 verification failed: $output" }
        val actual = JSONObject(output).optString("xxh64")
        if (actual != expected) {
            file.delete()
            error("The downloaded speech model failed verification (XXH64 $actual). Try again.")
        }
    }

    private fun fetch(
        address: String, part: File, size: Long?, cancelled: () -> Boolean, progress: (Long, Long) -> Unit,
    ): File {
        var url = URL(address)
        var redirects = 0
        while (true) {
            check(url.protocol == "https" && ALLOWED_HOSTS.matches(url.host)) { "Unexpected download host ${url.host}" }
            val have = part.length()
            if (size != null && have == size) return part
            val connection = url.openConnection() as HttpURLConnection
            try {
                connection.instanceFollowRedirects = false
                connection.connectTimeout = 15_000
                connection.readTimeout = 30_000
                connection.setRequestProperty("User-Agent", "DeviceBridge-Android")
                if (have > 0) connection.setRequestProperty("Range", "bytes=$have-")
                when (val status = connection.responseCode) {
                    in 300..399 -> {
                        check(++redirects <= 6) { "Too many redirects." }
                        url = URL(url, connection.getHeaderField("Location") ?: error("Redirect without a location."))
                        continue
                    }
                    200, 206 -> {
                        val append = status == 206 && have > 0
                        val total = size ?: (connection.contentLengthLong.takeIf { it > 0 }?.plus(if (append) have else 0) ?: -1)
                        RandomAccessFile(part, "rw").use { out ->
                            if (!append) out.setLength(0)
                            out.seek(out.length())
                            val buffer = ByteArray(256 * 1024)
                            var written = out.length()
                            var lastReport = 0L
                            connection.inputStream.use { input ->
                                while (true) {
                                    if (cancelled()) error("Download cancelled.")
                                    val read = input.read(buffer)
                                    if (read < 0) break
                                    out.write(buffer, 0, read)
                                    written += read
                                    check(size == null || written <= size) { "The server sent more data than expected." }
                                    if (written - lastReport >= 2L * 1024 * 1024) {
                                        lastReport = written
                                        progress(written, total)
                                    }
                                }
                            }
                            progress(written, total)
                        }
                        check(size == null || part.length() == size) { "The download ended early; try again to resume." }
                        return part
                    }
                    416 -> { part.delete(); continue }
                    else -> error("Download failed (HTTP $status).")
                }
            } finally {
                connection.disconnect()
            }
        }
    }
}

/** NeMo `AudioToMelSpectrogramPreprocessor` features for one 5 s window. */
internal object ParakeetFeatures {
    const val SAMPLE_RATE = 16_000
    const val FRAMES = 500
    const val MELS = 128
    const val WINDOW_SAMPLES = SAMPLE_RATE * 5
    private const val N_FFT = 512
    private const val WIN = 400
    private const val HOP = 160
    private const val BINS = N_FFT / 2 + 1
    private val window = DoubleArray(N_FFT).also { w ->
        val offset = (N_FFT - WIN) / 2
        // Symmetric Hann (torch.hann_window(400, periodic=False)) centred in the frame.
        for (n in 0 until WIN) w[offset + n] = 0.5 - 0.5 * cos(2.0 * PI * n / (WIN - 1))
    }
    private val filters: Array<DoubleArray> = slaneyMelFilters()
    private val cosTable = DoubleArray(N_FFT / 2) { cos(2.0 * PI * it / N_FFT) }
    private val sinTable = DoubleArray(N_FFT / 2) { -sin(2.0 * PI * it / N_FFT) }

    private fun hzToMel(hz: Double): Double {
        val fSp = 200.0 / 3
        val minLogHz = 1000.0
        val minLogMel = minLogHz / fSp
        val logStep = ln(6.4) / 27.0
        return if (hz < minLogHz) hz / fSp else minLogMel + ln(hz / minLogHz) / logStep
    }

    private fun melToHz(mel: Double): Double {
        val fSp = 200.0 / 3
        val minLogHz = 1000.0
        val minLogMel = minLogHz / fSp
        val logStep = ln(6.4) / 27.0
        return if (mel < minLogMel) fSp * mel else minLogHz * kotlin.math.exp(logStep * (mel - minLogMel))
    }

    /** librosa.filters.mel(sr=16000, n_fft=512, n_mels=128, norm="slaney"). */
    private fun slaneyMelFilters(): Array<DoubleArray> {
        val fft = DoubleArray(BINS) { it * SAMPLE_RATE.toDouble() / N_FFT }
        val low = hzToMel(0.0)
        val high = hzToMel(SAMPLE_RATE / 2.0)
        val points = DoubleArray(MELS + 2) { melToHz(low + (high - low) * it / (MELS + 1)) }
        return Array(MELS) { m ->
            val lowerWidth = points[m + 1] - points[m]
            val upperWidth = points[m + 2] - points[m + 1]
            val enorm = 2.0 / (points[m + 2] - points[m])
            DoubleArray(BINS) { k ->
                val lower = (fft[k] - points[m]) / lowerWidth
                val upper = (points[m + 2] - fft[k]) / upperWidth
                max(0.0, min(lower, upper)) * enorm
            }
        }
    }

    /** In-place radix-2 FFT of 512 points. */
    private fun fft(re: DoubleArray, im: DoubleArray) {
        var j = 0
        for (i in 1 until N_FFT) {
            var bit = N_FFT shr 1
            while (j and bit != 0) { j = j xor bit; bit = bit shr 1 }
            j = j xor bit
            if (i < j) {
                val tr = re[i]; re[i] = re[j]; re[j] = tr
                val ti = im[i]; im[i] = im[j]; im[j] = ti
            }
        }
        var len = 2
        while (len <= N_FFT) {
            val step = N_FFT / len
            for (start in 0 until N_FFT step len) {
                for (k in 0 until len / 2) {
                    val wr = cosTable[k * step]; val wi = sinTable[k * step]
                    val a = start + k; val b = a + len / 2
                    val xr = re[b] * wr - im[b] * wi
                    val xi = re[b] * wi + im[b] * wr
                    re[b] = re[a] - xr; im[b] = im[a] - xi
                    re[a] += xr; im[a] += xi
                }
            }
            len = len shl 1
        }
    }

    /** Normalised log-mel features, mel-major `[MELS][FRAMES]`, for at most 5 s of audio. */
    fun features(audio: FloatArray): FloatArray {
        require(audio.size <= WINDOW_SAMPLES) { "A window holds at most 5 s of audio." }
        val x = DoubleArray(WINDOW_SAMPLES)
        for (i in audio.indices) x[i] = audio[i].toDouble()
        // Pad short clips with faint noise, not silence: per-bin normalisation turns
        // silent padding into "average sound" and the model then repeats itself.
        val random = java.util.Random(audio.size.toLong())
        for (i in audio.size until WINDOW_SAMPLES) x[i] = (random.nextDouble() * 2 - 1) * 1e-4
        // Pre-emphasis, then zero padding of N_FFT/2 on both sides (centred frames).
        val padded = DoubleArray(WINDOW_SAMPLES + N_FFT)
        padded[N_FFT / 2] = x[0]
        for (i in 1 until WINDOW_SAMPLES) padded[N_FFT / 2 + i] = x[i] - 0.97 * x[i - 1]
        val mel = Array(MELS) { DoubleArray(FRAMES) }
        val re = DoubleArray(N_FFT)
        val im = DoubleArray(N_FFT)
        val power = DoubleArray(BINS)
        val guard = Math.pow(2.0, -24.0)
        for (t in 0 until FRAMES) {
            val start = t * HOP
            for (n in 0 until N_FFT) { re[n] = padded[start + n] * window[n]; im[n] = 0.0 }
            fft(re, im)
            for (k in 0 until BINS) power[k] = re[k] * re[k] + im[k] * im[k]
            for (m in 0 until MELS) {
                val f = filters[m]
                var sum = 0.0
                for (k in 0 until BINS) if (f[k] != 0.0) sum += f[k] * power[k]
                mel[m][t] = ln(sum + guard)
            }
        }
        val out = FloatArray(MELS * FRAMES)
        for (m in 0 until MELS) {
            val row = mel[m]
            val mean = row.average()
            var variance = 0.0
            for (v in row) variance += (v - mean) * (v - mean)
            val std = sqrt(variance / (FRAMES - 1))
            for (t in 0 until FRAMES) out[m * FRAMES + t] = ((row[t] - mean) / (std + 1e-5)).toFloat()
        }
        return out
    }

    /**
     * Splits audio into windows of at most 5 s, cutting each at the quietest 30 ms
     * frame of its last second so words are rarely cut in half.
     */
    fun windows(audio: FloatArray): List<IntRange> {
        val out = mutableListOf<IntRange>()
        var start = 0
        val frame = SAMPLE_RATE * 30 / 1000
        while (start < audio.size) {
            var end = min(audio.size, start + WINDOW_SAMPLES)
            if (end < audio.size) {
                var best = end
                var quietest = Double.MAX_VALUE
                var f = end - SAMPLE_RATE
                while (f + frame <= end) {
                    var energy = 0.0
                    for (i in f until f + frame) energy += audio[i] * audio[i]
                    if (energy < quietest) { quietest = energy; best = f + frame / 2 }
                    f += frame
                }
                end = best
            }
            out.add(start until end)
            start = end
        }
        return out
    }
}

/** Decode-only SentencePiece vocabulary from `tokenizer.json`. */
internal class ParakeetTokenizer(file: File) {
    private val pieces: Array<String?>
    private val markup = HashSet<Int>()

    init {
        val json = JSONObject(file.readText())
        val vocab = json.getJSONObject("model").get("vocab")
        val map = HashMap<Int, String>()
        when (vocab) {
            is JSONObject -> vocab.keys().forEach { piece -> map[vocab.getInt(piece)] = piece }
            is org.json.JSONArray -> for (i in 0 until vocab.length()) map[i] = vocab.getJSONArray(i).getString(0)
        }
        pieces = arrayOfNulls(map.keys.maxOrNull()?.plus(1) ?: 0)
        map.forEach { (id, piece) -> pieces[id] = piece }
        json.optJSONArray("added_tokens")?.let { added ->
            for (i in 0 until added.length()) {
                val token = added.getJSONObject(i)
                val content = token.optString("content")
                // Drop markup such as <unk> or <|nospeech|>, but keep ordinary pieces like digits.
                if (content.length > 2 && content.startsWith("<") && content.endsWith(">")) markup.add(token.getInt("id"))
            }
        }
    }

    fun decode(ids: IntArray): String {
        val text = StringBuilder()
        for (id in ids) {
            if (id < 0 || id >= pieces.size || id in markup) continue
            pieces[id]?.let { text.append(it) }
        }
        return text.toString().replace('▁', ' ').trim()
    }
}

/** The loaded LiteRT graph. Not thread-safe; used from one worker thread. */
internal class ParakeetEngine(modelFile: File, tokenizerFile: File) : Closeable {
    private val interpreter: Interpreter
    private val tokenizer = ParakeetTokenizer(tokenizerFile)
    private val encodeInput: String
    private val encodeOutput: String
    private val melBuffer: ByteBuffer
    private val encoderBuffer: ByteBuffer
    private val encoderFrames: Int
    private val stateless: Binding
    private val stateful: Binding
    private val stateH: ByteBuffer
    private val stateC: ByteBuffer
    private val stateHOut: ByteBuffer
    private val stateCOut: ByteBuffer

    private class Binding(
        val key: String, val encoder: String, val tokens: String, val h: String, val c: String,
        val logits: String, val hOut: String, val cOut: String, val slots: Int, val vocab: Int,
        val tokenBuffer: ByteBuffer, val logitsBuffer: ByteBuffer,
    )

    init {
        val threads = min(4, Runtime.getRuntime().availableProcessors()).coerceAtLeast(1)
        interpreter = Interpreter(modelFile, Interpreter.Options().setNumThreads(threads).setUseXNNPACK(true))
        val keys = interpreter.signatureKeys.toSet()
        check(keys.containsAll(listOf("encode", "decode", "decode_1"))) { "Unexpected speech model signatures: $keys" }
        encodeInput = interpreter.getSignatureInputs("encode").single()
        encodeOutput = interpreter.getSignatureOutputs("encode").single()
        val melShape = interpreter.getInputTensorFromSignature(encodeInput, "encode").shape()
        check(melShape.contentEquals(intArrayOf(1, ParakeetFeatures.MELS, ParakeetFeatures.FRAMES))) {
            "Unexpected feature shape ${melShape.contentToString()}"
        }
        val encoderShape = interpreter.getOutputTensorFromSignature(encodeOutput, "encode").shape()
        encoderFrames = encoderShape[2]
        melBuffer = direct(ParakeetFeatures.MELS * ParakeetFeatures.FRAMES * 4)
        encoderBuffer = direct(encoderShape.fold(1) { a, b -> a * b } * 4)
        stateless = bind("decode", encoderShape)
        stateful = bind("decode_1", encoderShape)
        val stateBytes = interpreter.getInputTensorFromSignature(stateless.h, "decode").numBytes()
        stateH = direct(stateBytes); stateC = direct(stateBytes)
        stateHOut = direct(stateBytes); stateCOut = direct(stateBytes)
    }

    private fun direct(bytes: Int): ByteBuffer = ByteBuffer.allocateDirect(bytes).order(ByteOrder.nativeOrder())

    /** Identifies a decoder signature's tensors by type and shape. */
    private fun bind(key: String, encoderShape: IntArray): Binding {
        var encoder: String? = null
        var tokens: String? = null
        var slots = 0
        val states = mutableListOf<String>()
        for (name in interpreter.getSignatureInputs(key)) {
            val tensor = interpreter.getInputTensorFromSignature(name, key)
            when {
                tensor.dataType() == DataType.INT32 && tensor.numDimensions() == 2 -> { tokens = name; slots = tensor.shape()[1] }
                tensor.shape().contentEquals(encoderShape) && encoder == null -> encoder = name
                else -> states.add(name)
            }
        }
        var logits: String? = null
        var logitsShape: IntArray? = null
        val stateOuts = mutableListOf<String>()
        for (name in interpreter.getSignatureOutputs(key)) {
            val tensor = interpreter.getOutputTensorFromSignature(name, key)
            if (tensor.numDimensions() == 4) { logits = name; logitsShape = tensor.shape() } else stateOuts.add(name)
        }
        check(encoder != null && tokens != null && states.size == 2 && logits != null && stateOuts.size == 2 && slots > 0) {
            "Could not bind the $key signature."
        }
        // Inputs and outputs are named args_N / output_N: h sorts before c on both sides.
        states.sort(); stateOuts.sort()
        val shape = logitsShape!!
        check(shape[1] == encoderFrames && shape[2] == slots) { "Unexpected $key logits ${shape.contentToString()}" }
        return Binding(key, encoder!!, tokens!!, states[0], states[1], logits!!, stateOuts[0], stateOuts[1],
            slots, shape[3], direct(slots * 4), direct(shape.fold(1) { a, b -> a * b } * 4))
    }

    private fun run(binding: Binding, tokens: IntArray, t: Int, slot: Int): FloatArray {
        binding.tokenBuffer.rewind()
        binding.tokenBuffer.asIntBuffer().put(tokens, 0, binding.slots)
        listOf(encoderBuffer, binding.tokenBuffer, stateH, stateC, binding.logitsBuffer, stateHOut, stateCOut).forEach { it.rewind() }
        interpreter.runSignature(
            mapOf(binding.encoder to encoderBuffer, binding.tokens to binding.tokenBuffer, binding.h to stateH, binding.c to stateC),
            mapOf(binding.logits to binding.logitsBuffer, binding.hOut to stateHOut, binding.cOut to stateCOut),
            binding.key,
        )
        val out = FloatArray(binding.vocab)
        // LiteRT leaves an output buffer's position at its end after writing.
        binding.logitsBuffer.rewind()
        val floats = binding.logitsBuffer.asFloatBuffer()
        floats.position((t * binding.slots + slot) * binding.vocab)
        floats.get(out)
        return out
    }

    private fun adoptState() {
        stateHOut.rewind(); stateCOut.rewind(); stateH.rewind(); stateC.rewind()
        stateH.put(stateHOut); stateC.put(stateCOut)
    }

    private fun zeroState() {
        for (b in listOf(stateH, stateC)) { b.rewind(); while (b.hasRemaining()) b.put(0) }
    }

    private fun argmax(values: FloatArray, from: Int, to: Int): Int {
        var best = from
        for (i in from + 1 until to) if (values[i] > values[best]) best = i
        return best
    }

    /** Greedy token-and-duration decoding of one encoded window. */
    private fun decodeWindow(): IntArray {
        val tokens = IntArray(stateless.slots).also { it[0] = BLANK }
        val emitted = mutableListOf<Int>()
        var slot = 0
        var useStateful = false
        var last = BLANK
        var t = 0
        while (t < encoderFrames && emitted.size < MAX_TOKENS) {
            val logits = if (useStateful) run(stateful, intArrayOf(last), t, 0) else run(stateless, tokens, t, slot)
            val vocabulary = logits.size - DURATIONS
            val token = argmax(logits, 0, vocabulary)
            if (token != BLANK) {
                emitted.add(token)
                if (useStateful) {
                    adoptState(); last = token
                } else {
                    slot++
                    if (slot < stateless.slots) tokens[slot] = token
                    else { useStateful = true; adoptState(); last = token }
                }
            }
            val duration = argmax(logits, vocabulary, logits.size) - vocabulary
            t += if (duration == 0 && token == BLANK) 1 else duration
        }
        return emitted.toIntArray()
    }

    fun transcribe(audio: FloatArray, cancelled: () -> Boolean = { false }): String {
        val text = StringBuilder()
        for (range in ParakeetFeatures.windows(audio)) {
            if (cancelled()) break
            if (range.isEmpty()) continue
            val features = ParakeetFeatures.features(audio.copyOfRange(range.first, range.last + 1))
            melBuffer.rewind(); melBuffer.asFloatBuffer().put(features)
            melBuffer.rewind(); encoderBuffer.rewind()
            interpreter.runSignature(mapOf(encodeInput to melBuffer), mapOf(encodeOutput to encoderBuffer), "encode")
            zeroState()
            val piece = tokenizer.decode(decodeWindow())
            if (piece.isNotEmpty()) {
                if (text.isNotEmpty()) text.append(' ')
                text.append(piece)
            }
        }
        return text.toString()
    }

    override fun close() = interpreter.close()

    companion object {
        const val BLANK = 8192
        const val DURATIONS = 5
        const val MAX_TOKENS = 80
    }
}

/**
 * Records 16 kHz mono audio for the dictation panel and transcribes it with
 * Parakeet when the user taps Done. The engine stays loaded between uses and is
 * released after a few idle minutes.
 */
internal class ParakeetDictation(
    private val context: Context,
    private val emit: (Map<String, Any?>) -> Unit,
) {
    private val worker = Executors.newSingleThreadExecutor()
    private var engine: ParakeetEngine? = null
    private var recorder: AudioRecord? = null
    private val recording = AtomicBoolean(false)
    private val cancelled = AtomicBoolean(false)
    private var lastUsed = 0L
    private val downloadCancelled = AtomicBoolean(false)
    @Volatile var downloading = false
        private set

    @SuppressLint("MissingPermission") // The caller checks RECORD_AUDIO first.
    fun start(): Map<String, Any?> {
        if (!ParakeetModel.installed(context)) return mapOf("ok" to false, "error" to "model")
        stop(cancel = true)
        val rate = ParakeetFeatures.SAMPLE_RATE
        val minBuffer = AudioRecord.getMinBufferSize(rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT)
        if (minBuffer <= 0) return mapOf("ok" to false, "error" to "audio")
        val record = AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, rate,
            AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT, max(minBuffer, rate))
        if (record.state != AudioRecord.STATE_INITIALIZED) {
            record.release()
            return mapOf("ok" to false, "error" to "audio")
        }
        recorder = record
        cancelled.set(false)
        recording.set(true)
        // Warm the graph while the user speaks.
        worker.execute { runCatching { loadedEngine() } }
        Thread({ capture(record) }, "parakeet-capture").start()
        return mapOf("ok" to true, "on_device" to true)
    }

    private fun loadedEngine(): ParakeetEngine {
        lastUsed = System.currentTimeMillis()
        return engine ?: ParakeetEngine(ParakeetModel.modelFile(context), ParakeetModel.tokenizerFile(context)).also { engine = it }
    }

    private fun capture(record: AudioRecord) {
        val maxSamples = ParakeetFeatures.SAMPLE_RATE * MAX_SECONDS
        val audio = FloatArray(maxSamples)
        var count = 0
        val chunk = ShortArray(ParakeetFeatures.SAMPLE_RATE / 10)
        try {
            record.startRecording()
            if (record.recordingState != AudioRecord.RECORDSTATE_RECORDING) {
                emit(mapOf("type" to "error", "message" to "The microphone could not be read."))
                return
            }
            emit(mapOf("type" to "ready", "on_device" to true))
            while (recording.get() && count < maxSamples) {
                val read = record.read(chunk, 0, chunk.size)
                if (read < 0) {
                    emit(mapOf("type" to "error", "message" to "The microphone could not be read."))
                    return
                }
                var energy = 0.0
                for (i in 0 until min(read, maxSamples - count)) {
                    val v = chunk[i] / 32768f
                    audio[count++] = v
                    energy += v * v
                }
                val rms = sqrt(energy / max(read, 1))
                // Map to the speech service's rough dB range used by the panel.
                emit(mapOf("type" to "level", "level" to (20 * log10(rms + 1e-6) + 50) / 4))
            }
        } finally {
            runCatching { record.stop() }
            record.release()
            if (recorder === record) recorder = null
        }
        if (cancelled.get()) return
        emit(mapOf("type" to "processing"))
        val samples = audio.copyOf(count)
        worker.execute {
            try {
                val text = if (samples.size < ParakeetFeatures.SAMPLE_RATE / 4) "" else loadedEngine().transcribe(samples) { cancelled.get() }
                lastUsed = System.currentTimeMillis()
                if (!cancelled.get()) emit(mapOf("type" to "final", "text" to text))
            } catch (error: Throwable) {
                emit(mapOf("type" to "error", "message" to "On-device speech recognition failed: ${error.message ?: error}"))
            } finally {
                scheduleUnload()
            }
        }
    }

    fun stop(cancel: Boolean) {
        if (cancel) cancelled.set(true)
        recording.set(false)
    }

    private fun scheduleUnload() {
        android.os.Handler(android.os.Looper.getMainLooper()).postDelayed({
            worker.execute {
                if (!recording.get() && System.currentTimeMillis() - lastUsed >= IDLE_UNLOAD_MS) {
                    engine?.close(); engine = null
                }
            }
        }, IDLE_UNLOAD_MS + 1000)
    }

    fun download() {
        if (downloading) return
        downloading = true
        downloadCancelled.set(false)
        Thread({
            try {
                ParakeetModel.download(context, { bytes, total ->
                    emit(mapOf("type" to "model", "state" to "downloading", "bytes" to bytes, "total" to total))
                }, { downloadCancelled.get() })
                emit(mapOf("type" to "model", "state" to "installed"))
            } catch (error: Throwable) {
                emit(mapOf("type" to "model", "state" to "failed", "message" to (error.message ?: error.toString())))
            } finally {
                downloading = false
            }
        }, "parakeet-download").start()
    }

    fun cancelDownload() = downloadCancelled.set(true)

    /** Debug builds only: transcribes a 16 kHz mono PCM16 WAV through the same engine. */
    fun transcribeWav(path: String): Map<String, Any?> {
        val bytes = File(path).readBytes()
        val buffer = ByteBuffer.wrap(bytes).order(ByteOrder.LITTLE_ENDIAN)
        check(String(bytes, 0, 4) == "RIFF" && String(bytes, 8, 4) == "WAVE") { "Not a WAV file" }
        var offset = 12
        var data: FloatArray? = null
        while (offset + 8 <= bytes.size) {
            val id = String(bytes, offset, 4)
            val size = buffer.getInt(offset + 4)
            if (id == "fmt ") {
                check(buffer.getShort(offset + 8).toInt() == 1 && buffer.getShort(offset + 10).toInt() == 1 &&
                    buffer.getInt(offset + 12) == ParakeetFeatures.SAMPLE_RATE && buffer.getShort(offset + 22).toInt() == 16) {
                    "Expected 16 kHz mono PCM16"
                }
            } else if (id == "data") {
                val samples = min(size, bytes.size - offset - 8) / 2
                data = FloatArray(samples) { buffer.getShort(offset + 8 + it * 2) / 32768f }
                break
            }
            offset += 8 + size + (size and 1)
        }
        val audio = data ?: error("WAV has no data")
        val started = System.nanoTime()
        val engine = loadedEngine()
        val loaded = System.nanoTime()
        val text = engine.transcribe(audio)
        val done = System.nanoTime()
        scheduleUnload()
        return mapOf("text" to text, "load_ms" to (loaded - started) / 1_000_000, "transcribe_ms" to (done - loaded) / 1_000_000,
            "seconds" to audio.size / ParakeetFeatures.SAMPLE_RATE.toDouble())
    }

    fun delete() {
        worker.execute {
            engine?.close(); engine = null
            ParakeetModel.delete(context)
        }
    }

    companion object {
        const val MAX_SECONDS = 120
        const val IDLE_UNLOAD_MS = 5 * 60 * 1000L
    }
}
