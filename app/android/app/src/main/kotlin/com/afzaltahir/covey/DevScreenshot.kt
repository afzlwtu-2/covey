// Developer Mode screenshots through PixelCopy of Flutter's SurfaceView (or its TextureView's bitmap), which reads what the display shows, because Flutter's RepaintBoundary.toImage returned scrambled tiles on the POCO's Mali GPU.
package com.afzaltahir.covey

import android.app.Activity
import android.graphics.Bitmap
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper
import android.view.PixelCopy
import android.view.SurfaceView
import android.view.TextureView
import android.view.View
import android.view.ViewGroup
import io.flutter.plugin.common.MethodChannel
import java.io.ByteArrayOutputStream

object DevScreenshot {
    /** The view Flutter draws into (FlutterSurfaceView or FlutterTextureView), else the first
     *  SurfaceView or TextureView found depth-first. */
    private fun flutterSurface(root: View): View? {
        var any: View? = null
        fun walk(view: View): View? {
            if (view is SurfaceView || view is TextureView) {
                if (view.javaClass.name.startsWith("io.flutter.")) return view
                if (any == null) any = view
            }
            if (view is ViewGroup) {
                for (i in 0 until view.childCount) walk(view.getChildAt(i))?.let { return it }
            }
            return null
        }
        return walk(root) ?: any
    }

    /** Whether every sampled pixel is the same (a black or empty copy). */
    private fun blank(bitmap: Bitmap): Boolean {
        val first = bitmap.getPixel(0, 0)
        for (y in 0 until bitmap.height step maxOf(1, bitmap.height / 24)) {
            for (x in 0 until bitmap.width step maxOf(1, bitmap.width / 16)) {
                if (bitmap.getPixel(x, y) != first) return false
            }
        }
        return true
    }

    /** Copies what Flutter shows into a PNG of [width]×[height] (the surface's own size when 0). */
    fun capture(activity: Activity, width: Int, height: Int, result: MethodChannel.Result) {
        val main = Handler(Looper.getMainLooper())
        val surface = activity.window?.decorView?.let { flutterSurface(it) }
        val w = surface?.width ?: 0
        val h = surface?.height ?: 0
        if (surface == null || w <= 0 || h <= 0) {
            result.error("no_surface", "Flutter's surface is not shown.", null)
            return
        }
        val thread = HandlerThread("covey-dev-screenshot").apply { start() }
        val worker = Handler(thread.looper)
        fun finish(bitmap: Bitmap) {
            try {
                if (blank(bitmap)) {
                    main.post { result.error("blank", "The copy came back blank.", null) }
                    return
                }
                val out = if (width > 0 && height > 0 && (width != bitmap.width || height != bitmap.height)) {
                    Bitmap.createScaledBitmap(bitmap, width, height, true)
                } else {
                    bitmap
                }
                val png = ByteArrayOutputStream().use { stream ->
                    out.compress(Bitmap.CompressFormat.PNG, 100, stream)
                    stream.toByteArray()
                }
                val size = mapOf("png" to png, "width" to out.width, "height" to out.height)
                if (out !== bitmap) out.recycle()
                main.post { result.success(size) }
            } catch (e: Throwable) {
                main.post { result.error("pixel_copy", e.message, null) }
            } finally {
                bitmap.recycle()
                thread.quitSafely()
            }
        }
        try {
            if (surface is TextureView) {
                val bitmap = surface.bitmap
                if (bitmap == null) {
                    thread.quitSafely()
                    result.error("pixel_copy", "The texture has no image yet.", null)
                } else {
                    worker.post { finish(bitmap) }
                }
                return
            }
            val bitmap = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
            PixelCopy.request(surface as SurfaceView, bitmap, { code ->
                if (code == PixelCopy.SUCCESS) {
                    finish(bitmap)
                } else {
                    bitmap.recycle()
                    thread.quitSafely()
                    main.post { result.error("pixel_copy", "PixelCopy failed with code $code", null) }
                }
            }, worker)
        } catch (e: Throwable) {
            thread.quitSafely()
            result.error("pixel_copy", e.message, null)
        }
    }
}
