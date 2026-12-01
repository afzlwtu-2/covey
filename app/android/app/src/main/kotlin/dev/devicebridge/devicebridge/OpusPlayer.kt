package dev.devicebridge.devicebridge

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import android.media.MediaCodec
import android.media.MediaFormat
import android.os.Build
import android.util.Log
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.TimeUnit

/**
 * Plays a remote desktop's Opus stream (48 kHz stereo, 20 ms packets) with
 * the platform decoder and a low-latency AudioTrack. Latency is bounded:
 * when more than [MAX_BACKLOG_MS] is waiting to play, new audio is dropped
 * instead of drifting behind the picture.
 */
class OpusPlayer {
    private companion object {
        const val TAG = "DeviceBridge.Audio"
        const val RATE = 48000
        const val CHANNELS = 2
        const val PRE_SKIP = 312
        const val MAX_BACKLOG_MS = 150
    }

    private val packets = ArrayBlockingQueue<ByteArray>(32)
    @Volatile private var running = true
    private val thread = Thread({ run() }, "DeviceBridge desktop audio").apply { isDaemon = true; start() }

    /** Queues one packet; drops it if the player is behind. */
    fun push(packet: ByteArray) {
        if (running) packets.offer(packet)
    }

    fun close() {
        running = false
        thread.interrupt()
    }

    private fun opusHead(): ByteArray = ByteBuffer.allocate(19).order(ByteOrder.LITTLE_ENDIAN).apply {
        put("OpusHead".toByteArray())
        put(1) // version
        put(CHANNELS.toByte())
        putShort(PRE_SKIP.toShort())
        putInt(RATE)
        putShort(0) // output gain
        put(0) // mapping family
    }.array()

    private fun nanos(v: Long): ByteBuffer = ByteBuffer.allocate(8).order(ByteOrder.LITTLE_ENDIAN).putLong(v).apply { flip() }

    private fun run() {
        var codec: MediaCodec? = null
        var track: AudioTrack? = null
        try {
            val format = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_OPUS, RATE, CHANNELS).apply {
                setByteBuffer("csd-0", ByteBuffer.wrap(opusHead()))
                setByteBuffer("csd-1", nanos(PRE_SKIP * 1_000_000_000L / RATE))
                setByteBuffer("csd-2", nanos(80_000_000L))
            }
            val c = MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_AUDIO_OPUS)
            c.configure(format, null, null, 0)
            c.start()
            codec = c
            val min = AudioTrack.getMinBufferSize(RATE, AudioFormat.CHANNEL_OUT_STEREO, AudioFormat.ENCODING_PCM_16BIT)
            val builder = AudioTrack.Builder()
                .setAudioAttributes(AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_UNKNOWN).build())
                .setAudioFormat(AudioFormat.Builder()
                    .setSampleRate(RATE)
                    .setChannelMask(AudioFormat.CHANNEL_OUT_STEREO)
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT).build())
                .setTransferMode(AudioTrack.MODE_STREAM)
                .setBufferSizeInBytes(maxOf(min, RATE * CHANNELS * 2 * 80 / 1000))
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                builder.setPerformanceMode(AudioTrack.PERFORMANCE_MODE_LOW_LATENCY)
            }
            val t = builder.build()
            t.play()
            track = t
            val info = MediaCodec.BufferInfo()
            var written = 0L // frames
            var pts = 0L
            while (running) {
                val p = packets.poll(100, TimeUnit.MILLISECONDS) ?: continue
                val inIndex = c.dequeueInputBuffer(20_000)
                if (inIndex >= 0) {
                    c.getInputBuffer(inIndex)?.apply { clear(); put(p) }
                    c.queueInputBuffer(inIndex, 0, p.size, pts, 0)
                    pts += 20_000
                }
                while (true) {
                    val out = c.dequeueOutputBuffer(info, 0)
                    if (out < 0) break
                    val buf = c.getOutputBuffer(out)
                    if (buf != null && info.size > 0) {
                        val backlogMs = (written - t.playbackHeadPosition.toLong()) * 1000 / RATE
                        if (backlogMs < MAX_BACKLOG_MS) {
                            buf.position(info.offset)
                            buf.limit(info.offset + info.size)
                            val n = t.write(buf, info.size, AudioTrack.WRITE_NON_BLOCKING)
                            if (n > 0) written += n / (CHANNELS * 2)
                        }
                    }
                    c.releaseOutputBuffer(out, false)
                }
            }
        } catch (_: InterruptedException) {
        } catch (e: Exception) {
            Log.w(TAG, "audio stopped", e)
        } finally {
            runCatching { track?.stop() }
            runCatching { track?.release() }
            runCatching { codec?.stop() }
            runCatching { codec?.release() }
        }
    }
}
