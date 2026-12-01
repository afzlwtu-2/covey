package dev.devicebridge.devicebridge

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioPlaybackCaptureConfiguration
import android.media.AudioRecord
import android.media.MediaCodec
import android.media.MediaFormat
import android.media.projection.MediaProjection
import android.os.Build
import android.os.SystemClock
import android.util.Log

/**
 * Shares what apps on this phone play (Android 10+ playback capture, through
 * the screen-sharing grant) as Opus, 48 kHz stereo. Silent stretches are
 * not encoded at all, so a quiet phone sends nothing. Apps that opt out of
 * capture (calls, some streaming apps) are not heard, as Android requires.
 */
class DesktopAudioShare private constructor(
    private val record: AudioRecord,
    private val codec: MediaCodec,
    private val send: (pts: Long, packet: ByteArray) -> Unit,
) {
    companion object {
        private const val TAG = "DeviceBridge.AudioShare"
        private const val RATE = 48000
        private const val CHANNELS = 2
        private const val FRAME_BYTES = RATE / 50 * CHANNELS * 2 // 20 ms of PCM16
        private const val SILENCE = 16 // peak sample magnitude treated as silence

        fun canCapture(context: Context) = Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q &&
            context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED

        /** Starts sharing, or returns null when this phone cannot. */
        @SuppressLint("MissingPermission")
        fun start(context: Context, projection: MediaProjection, kbps: Int, send: (Long, ByteArray) -> Unit): DesktopAudioShare? {
            if (!canCapture(context) || Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return null
            return try {
                val capture = AudioPlaybackCaptureConfiguration.Builder(projection)
                    .addMatchingUsage(AudioAttributes.USAGE_MEDIA)
                    .addMatchingUsage(AudioAttributes.USAGE_GAME)
                    .addMatchingUsage(AudioAttributes.USAGE_UNKNOWN)
                    .build()
                val format = AudioFormat.Builder()
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                    .setSampleRate(RATE)
                    .setChannelMask(AudioFormat.CHANNEL_IN_STEREO)
                    .build()
                val min = AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_STEREO, AudioFormat.ENCODING_PCM_16BIT)
                val record = AudioRecord.Builder()
                    .setAudioFormat(format)
                    .setBufferSizeInBytes(maxOf(min, FRAME_BYTES * 4))
                    .setAudioPlaybackCaptureConfig(capture)
                    .build()
                val codec = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_OPUS)
                codec.configure(MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_OPUS, RATE, CHANNELS).apply {
                    setInteger(MediaFormat.KEY_BIT_RATE, kbps.coerceIn(16, 128) * 1000)
                }, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
                codec.start()
                record.startRecording()
                DesktopAudioShare(record, codec, send).also { it.thread.start() }
            } catch (e: Exception) {
                Log.w(TAG, "sound sharing unavailable", e)
                null
            }
        }
    }

    @Volatile private var running = true
    private val thread = Thread({ loop() }, "DeviceBridge audio share").apply { isDaemon = true }

    private fun loop() {
        val pcm = ByteArray(FRAME_BYTES)
        val info = MediaCodec.BufferInfo()
        val start = SystemClock.elapsedRealtimeNanos() / 1000
        try {
            while (running) {
                var got = 0
                while (got < FRAME_BYTES && running) {
                    val n = record.read(pcm, got, FRAME_BYTES - got)
                    if (n <= 0) break
                    got += n
                }
                if (got < FRAME_BYTES) continue
                if (!silent(pcm)) {
                    val index = codec.dequeueInputBuffer(20_000)
                    if (index >= 0) {
                        codec.getInputBuffer(index)?.apply { clear(); put(pcm) }
                        codec.queueInputBuffer(index, 0, FRAME_BYTES, SystemClock.elapsedRealtimeNanos() / 1000 - start, 0)
                    }
                }
                while (true) {
                    val out = codec.dequeueOutputBuffer(info, 0)
                    if (out < 0) break
                    if (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG == 0 && info.size > 0) {
                        val data = ByteArray(info.size)
                        codec.getOutputBuffer(out)?.apply { position(info.offset); get(data) }
                        send(info.presentationTimeUs, data)
                    }
                    codec.releaseOutputBuffer(out, false)
                }
            }
        } catch (e: Exception) {
            if (running) Log.w(TAG, "sound sharing stopped", e)
        } finally {
            runCatching { record.stop() }
            runCatching { record.release() }
            runCatching { codec.stop() }
            runCatching { codec.release() }
        }
    }

    private fun silent(pcm: ByteArray): Boolean {
        var i = 0
        while (i + 1 < pcm.size) {
            val v = (pcm[i].toInt() and 0xff) or (pcm[i + 1].toInt() shl 8)
            if (v > SILENCE || v < -SILENCE) return false
            i += 2
        }
        return true
    }

    fun close() {
        running = false
        thread.interrupt()
    }
}
