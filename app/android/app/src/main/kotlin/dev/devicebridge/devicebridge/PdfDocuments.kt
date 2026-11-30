package dev.devicebridge.devicebridge

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.pdf.PdfRenderer
import android.os.Build
import android.os.ParcelFileDescriptor
import android.system.Os
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileOutputStream
import java.net.HttpURLConnection
import java.net.URL
import java.util.UUID

/**
 * Renders PDF pages with the platform PdfRenderer. PdfRenderer needs a seekable
 * descriptor, so the loopback stream is copied to an anonymous memory file on
 * Android 11+, or to a private cache file that is deleted on close otherwise.
 */
internal class PdfDocuments(private val context: Context) {
    private class Doc(val renderer: PdfRenderer, val descriptor: ParcelFileDescriptor, val file: File?)

    private val docs = mutableMapOf<String, Doc>()

    @Synchronized
    fun open(url: String): Map<String, Any> {
        check(url.startsWith("http://127.0.0.1:")) { "Only the app's own media stream can be opened" }
        val connection = URL(url).openConnection() as HttpURLConnection
        connection.connectTimeout = 10_000
        connection.readTimeout = 60_000
        var file: File? = null
        val descriptor: ParcelFileDescriptor
        try {
            check(connection.responseCode == 200) { "PDF unavailable (HTTP ${connection.responseCode})" }
            val length = connection.contentLengthLong
            check(length in 1..MAX_BYTES) { "PDF is empty or larger than 512 MiB" }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val fd = Os.memfd_create("devicebridge-pdf", 0)
                descriptor = ParcelFileDescriptor.dup(fd)
                Os.close(fd)
                FileOutputStream(descriptor.fileDescriptor).let { out ->
                    connection.inputStream.use { it.copyTo(out, 256 * 1024) }
                    out.flush()
                }
                Os.lseek(descriptor.fileDescriptor, 0, android.system.OsConstants.SEEK_SET)
            } else {
                file = File(context.cacheDir, "pdf-${UUID.randomUUID()}.pdf")
                FileOutputStream(file).use { out -> connection.inputStream.use { it.copyTo(out, 256 * 1024) } }
                descriptor = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
            }
        } catch (e: Exception) {
            file?.delete()
            throw e
        } finally {
            connection.disconnect()
        }
        val renderer = try { PdfRenderer(descriptor) } catch (e: Exception) {
            descriptor.close(); file?.delete(); throw IllegalStateException("This PDF cannot be opened: ${e.message}")
        }
        val handle = UUID.randomUUID().toString()
        docs[handle] = Doc(renderer, descriptor, file)
        return mapOf("handle" to handle, "pages" to renderer.pageCount)
    }

    @Synchronized
    fun render(handle: String, index: Int, width: Int): ByteArray {
        val doc = docs[handle] ?: error("PDF is closed")
        check(index in 0 until doc.renderer.pageCount) { "No such page" }
        doc.renderer.openPage(index).use { page ->
            val w = width.coerceIn(200, 2400)
            val h = (w.toLong() * page.height / page.width.coerceAtLeast(1)).toInt().coerceIn(1, 4000)
            val bitmap = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
            bitmap.eraseColor(Color.WHITE)
            page.render(bitmap, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
            val out = ByteArrayOutputStream()
            bitmap.compress(Bitmap.CompressFormat.PNG, 100, out)
            bitmap.recycle()
            return out.toByteArray()
        }
    }

    @Synchronized
    fun close(handle: String) {
        docs.remove(handle)?.let { doc ->
            runCatching { doc.renderer.close() }
            runCatching { doc.descriptor.close() }
            doc.file?.delete()
        }
    }

    companion object { private const val MAX_BYTES = 512L * 1024 * 1024 }
}
