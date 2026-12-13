package com.afzaltahir.covey

import android.annotation.SuppressLint
import android.content.Context
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.media.MediaRecorder
import java.io.ByteArrayOutputStream
import java.io.File
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.log10
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sqrt

/**
 * Records one spoken message for AI transcription (Live mode's Roman Urdu, which Android's own
 * recognizers do not offer): it stops by itself once the speaker pauses, encodes the speech as
 * compact AAC (about 4 KB a second) and reports the file; the app sends it to the chat's device,
 * which transcribes it with Gemini. Events: ready, level, speaking, processing, recorded {path,
 * mime, ms} or error (code 6 when nothing was said).
 */
internal class CloudDictation(
    private val context: Context,
    private val emit: (Map<String, Any?>) -> Unit,
) {
    private val recording = AtomicBoolean(false)
    private val cancelled = AtomicBoolean(false)

    @SuppressLint("MissingPermission") // The caller checks RECORD_AUDIO first.
    fun start(): Map<String, Any?> {
        stop(cancel = true)
        val minBuffer = AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT)
        if (minBuffer <= 0) return mapOf("ok" to false, "error" to "audio")
        val record = AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, RATE,
            AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT, max(minBuffer, RATE))
        if (record.state != AudioRecord.STATE_INITIALIZED) {
            record.release()
            return mapOf("ok" to false, "error" to "audio")
        }
        cancelled.set(false)
        recording.set(true)
        Thread({ capture(record) }, "covey-cloud-dictation").start()
        return mapOf("ok" to true, "on_device" to false)
    }

    /** Ends the recording: [cancel] drops it, otherwise what was said is sent. */
    fun stop(cancel: Boolean) {
        if (cancel) cancelled.set(true)
        recording.set(false)
    }

    private fun capture(record: AudioRecord) {
        val chunk = ShortArray(RATE / 10) // 100 ms
        val pcm = ByteArrayOutputStream()
        var floor = 0.0
        val warm = ArrayList<Double>()
        var elapsed = 0
        var loudMs = 0
        var quietMs = 0
        var heard = false
        try {
            record.startRecording()
            if (record.recordingState != AudioRecord.RECORDSTATE_RECORDING) {
                emit(mapOf("type" to "error", "code" to 3, "message" to "The microphone could not be read."))
                return
            }
            emit(mapOf("type" to "ready", "on_device" to false))
            while (recording.get() && elapsed < MAX_MS) {
                val read = record.read(chunk, 0, chunk.size)
                if (read < 0) {
                    emit(mapOf("type" to "error", "code" to 3, "message" to "The microphone could not be read."))
                    return
                }
                var energy = 0.0
                for (i in 0 until read) {
                    val v = chunk[i].toInt()
                    pcm.write(v and 0xff)
                    pcm.write((v shr 8) and 0xff)
                    val f = v / 32768.0
                    energy += f * f
                }
                val db = 20 * log10(sqrt(energy / max(read, 1)) + 1e-6)
                emit(mapOf("type" to "level", "level" to (db + 50) / 4))
                elapsed += 100
                if (elapsed <= WARM_MS) {
                    warm.add(db)
                    if (elapsed == WARM_MS) floor = warm.average()
                    continue
                }
                val loud = db > max(floor + 12, -45.0)
                if (loud) {
                    loudMs += 100
                    quietMs = 0
                    if (!heard && loudMs >= 200) {
                        heard = true
                        emit(mapOf("type" to "speaking"))
                    }
                } else {
                    quietMs += 100
                    if (!heard) {
                        loudMs = 0
                        floor = floor * 0.9 + db * 0.1 // follow the room while waiting
                    }
                }
                if (heard && quietMs >= END_SILENCE_MS) break
                if (!heard && elapsed >= NO_SPEECH_MS) break
            }
        } finally {
            runCatching { record.stop() }
            record.release()
        }
        recording.set(false)
        if (cancelled.get()) return
        if (!heard) {
            emit(mapOf("type" to "error", "code" to 6, "message" to "Nothing was heard."))
            return
        }
        emit(mapOf("type" to "processing"))
        try {
            // Drop most of the trailing silence: less to send.
            val bytes = pcm.toByteArray()
            val keep = max(0, bytes.size - (END_SILENCE_MS - 400) * RATE / 1000 * 2)
            val file = File(context.cacheDir, "covey-voice-message.aac")
            file.writeBytes(encodeAac(bytes.copyOf(keep)))
            emit(mapOf("type" to "recorded", "path" to file.absolutePath, "mime" to "audio/aac", "ms" to elapsed))
        } catch (error: Throwable) {
            emit(mapOf("type" to "error", "code" to 3, "message" to "The recording could not be encoded: ${error.message ?: error}"))
        }
    }

    private fun encodeAac(pcm: ByteArray): ByteArray {
        val format = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_AAC, RATE, 1).apply {
            setInteger(MediaFormat.KEY_AAC_PROFILE, MediaCodecInfo.CodecProfileLevel.AACObjectLC)
            setInteger(MediaFormat.KEY_BIT_RATE, 32_000)
            setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, 16_384)
        }
        val codec = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_AAC)
        val out = ByteArrayOutputStream()
        try {
            codec.configure(format, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
            codec.start()
            val info = MediaCodec.BufferInfo()
            var offset = 0
            var inputDone = false
            var pts = 0L
            while (true) {
                if (!inputDone) {
                    val i = codec.dequeueInputBuffer(10_000)
                    if (i >= 0) {
                        val buf = codec.getInputBuffer(i)!!
                        buf.clear()
                        val n = min(buf.remaining(), pcm.size - offset)
                        if (n <= 0) {
                            codec.queueInputBuffer(i, 0, 0, pts, MediaCodec.BUFFER_FLAG_END_OF_STREAM)
                            inputDone = true
                        } else {
                            buf.put(pcm, offset, n)
                            codec.queueInputBuffer(i, 0, n, pts, 0)
                            offset += n
                            pts += n / 2 * 1_000_000L / RATE
                        }
                    }
                }
                val o = codec.dequeueOutputBuffer(info, 10_000)
                if (o >= 0) {
                    if (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG == 0 && info.size > 0) {
                        val b = codec.getOutputBuffer(o)!!
                        b.position(info.offset)
                        b.limit(info.offset + info.size)
                        out.write(adts(info.size + 7))
                        val frame = ByteArray(info.size)
                        b.get(frame)
                        out.write(frame)
                    }
                    codec.releaseOutputBuffer(o, false)
                    if (info.flags and MediaCodec.BUFFER_FLAG_END_OF_STREAM != 0) break
                }
            }
            codec.stop()
        } finally {
            codec.release()
        }
        return out.toByteArray()
    }

    /** The 7-byte ADTS header of one AAC-LC frame (16 kHz, mono). */
    private fun adts(length: Int): ByteArray {
        val profile = 2 // AAC LC
        val freq = 8 // 16 kHz
        val channels = 1
        return byteArrayOf(
            0xFF.toByte(),
            0xF1.toByte(),
            (((profile - 1) shl 6) + (freq shl 2) + (channels shr 2)).toByte(),
            (((channels and 3) shl 6) + (length shr 11)).toByte(),
            ((length and 0x7FF) shr 3).toByte(),
            (((length and 7) shl 5) + 0x1F).toByte(),
            0xFC.toByte(),
        )
    }

    private companion object {
        const val RATE = 16_000
        const val WARM_MS = 300
        const val END_SILENCE_MS = 1_400
        const val NO_SPEECH_MS = 8_000
        const val MAX_MS = 60_000
    }
}
