package dev.devicebridge.devicebridge

import android.os.SystemClock
import android.view.InputDevice
import android.view.InputEvent
import android.view.KeyCharacterMap
import android.view.KeyEvent
import android.view.MotionEvent

/**
 * Remote desktop input injector for the Root and Shizuku tiers. It runs as
 * `app_process` under the shell (Shizuku) or root user, which hold
 * INJECT_EVENTS, and reads one command per line on stdin:
 *
 *   t ACTION ID X Y   touch, ACTION 0 down / 1 move / 2 up / 3 cancel, pixels
 *   m X Y             mouse move (hover)
 *   b BUTTON DOWN X Y mouse button (1 left, 2 middle, 3 right)
 *   w DY              wheel, in 1/120 detents
 *   k CODE DOWN       Android key code
 *   x TEXT            ASCII text through the virtual keyboard map
 *
 * Events go through InputManager.injectInputEvent, so taps and drags are as
 * fast as local touches (no per-event `input` command start-up).
 */
object InputServer {
    private const val ASYNC = 0 // INJECT_INPUT_EVENT_MODE_ASYNC
    private lateinit var inject: (InputEvent) -> Unit
    private val pointers = LinkedHashMap<Int, FloatArray>() // id -> x, y
    private var downTime = 0L
    private var buttons = 0
    private var mouseX = 0f
    private var mouseY = 0f

    @JvmStatic
    fun main(args: Array<String>) {
        inject = resolveInjector()
        println("ready")
        System.out.flush()
        val input = System.`in`.bufferedReader()
        while (true) {
            val line = input.readLine() ?: break
            runCatching { handle(line) }.onFailure { System.err.println("input: ${it.message}") }
        }
    }

    private fun resolveInjector(): (InputEvent) -> Unit {
        // Android 14 moved the instance to InputManagerGlobal.
        val (instance, cls) = runCatching {
            val c = Class.forName("android.hardware.input.InputManagerGlobal")
            c.getMethod("getInstance").invoke(null) to c
        }.getOrElse {
            val c = Class.forName("android.hardware.input.InputManager")
            c.getMethod("getInstance").invoke(null) to c
        }
        val method = cls.getMethod("injectInputEvent", InputEvent::class.java, Int::class.javaPrimitiveType)
        return { event -> method.invoke(instance, event, ASYNC) }
    }

    private fun handle(line: String) {
        val p = line.split(' ', limit = 6)
        when (p[0]) {
            "t" -> touch(p[1].toInt(), p[2].toInt(), p[3].toFloat(), p[4].toFloat())
            "m" -> {
                mouseX = p[1].toFloat(); mouseY = p[2].toFloat()
                mouse(if (buttons == 0) MotionEvent.ACTION_HOVER_MOVE else MotionEvent.ACTION_MOVE)
            }
            "b" -> {
                mouseX = p[3].toFloat(); mouseY = p[4].toFloat()
                val bit = when (p[1].toInt()) {
                    2 -> MotionEvent.BUTTON_TERTIARY
                    3 -> MotionEvent.BUTTON_SECONDARY
                    else -> MotionEvent.BUTTON_PRIMARY
                }
                if (p[2] == "1") {
                    if (buttons == 0) downTime = SystemClock.uptimeMillis()
                    buttons = buttons or bit
                    mouse(MotionEvent.ACTION_DOWN)
                } else {
                    buttons = buttons and bit.inv()
                    mouse(MotionEvent.ACTION_UP)
                }
            }
            "w" -> scroll(p[1].toFloat() / 120f)
            "k" -> key(p[1].toInt(), p[2] == "1")
            "x" -> text(line.substring(2))
        }
    }

    private fun touch(action: Int, id: Int, x: Float, y: Float) {
        val now = SystemClock.uptimeMillis()
        when (action) {
            0 -> {
                if (pointers.isEmpty()) downTime = now
                pointers[id] = floatArrayOf(x, y)
                val index = pointers.keys.indexOf(id)
                motion(if (pointers.size == 1) MotionEvent.ACTION_DOWN
                else MotionEvent.ACTION_POINTER_DOWN or (index shl MotionEvent.ACTION_POINTER_INDEX_SHIFT), now)
            }
            1 -> {
                pointers[id]?.let { it[0] = x; it[1] = y } ?: return
                motion(MotionEvent.ACTION_MOVE, now)
            }
            else -> {
                if (id !in pointers) return
                pointers[id]!!.let { it[0] = x; it[1] = y }
                val index = pointers.keys.indexOf(id)
                val up = when {
                    action == 3 -> MotionEvent.ACTION_CANCEL
                    pointers.size == 1 -> MotionEvent.ACTION_UP
                    else -> MotionEvent.ACTION_POINTER_UP or (index shl MotionEvent.ACTION_POINTER_INDEX_SHIFT)
                }
                motion(up, now)
                pointers.remove(id)
            }
        }
    }

    private fun motion(action: Int, now: Long) {
        val ids = pointers.keys.toList()
        val props = Array(ids.size) { i ->
            MotionEvent.PointerProperties().apply { id = ids[i]; toolType = MotionEvent.TOOL_TYPE_FINGER }
        }
        val coords = Array(ids.size) { i ->
            MotionEvent.PointerCoords().apply {
                val p = pointers.getValue(ids[i]); x = p[0]; y = p[1]; pressure = 1f; size = 1f
            }
        }
        val e = MotionEvent.obtain(downTime, now, action, ids.size, props, coords, 0, 0, 1f, 1f,
            0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0)
        inject(e)
        e.recycle()
    }

    private fun mouse(action: Int) {
        val now = SystemClock.uptimeMillis()
        val props = arrayOf(MotionEvent.PointerProperties().apply { id = 0; toolType = MotionEvent.TOOL_TYPE_MOUSE })
        val coords = arrayOf(MotionEvent.PointerCoords().apply { x = mouseX; y = mouseY; pressure = 1f; size = 1f })
        val e = MotionEvent.obtain(if (buttons == 0 && action != MotionEvent.ACTION_UP) now else downTime, now, action, 1,
            props, coords, 0, buttons, 1f, 1f, 0, 0, InputDevice.SOURCE_MOUSE, 0)
        inject(e)
        e.recycle()
    }

    private fun scroll(steps: Float) {
        val now = SystemClock.uptimeMillis()
        val props = arrayOf(MotionEvent.PointerProperties().apply { id = 0; toolType = MotionEvent.TOOL_TYPE_MOUSE })
        val coords = arrayOf(MotionEvent.PointerCoords().apply {
            x = mouseX; y = mouseY; setAxisValue(MotionEvent.AXIS_VSCROLL, steps)
        })
        val e = MotionEvent.obtain(now, now, MotionEvent.ACTION_SCROLL, 1, props, coords, 0, 0, 1f, 1f,
            0, 0, InputDevice.SOURCE_MOUSE, 0)
        inject(e)
        e.recycle()
    }

    private fun key(code: Int, down: Boolean) {
        val now = SystemClock.uptimeMillis()
        inject(KeyEvent(now, now, if (down) KeyEvent.ACTION_DOWN else KeyEvent.ACTION_UP, code, 0, 0,
            KeyCharacterMap.VIRTUAL_KEYBOARD, 0, 0, InputDevice.SOURCE_KEYBOARD))
    }

    private fun text(s: String) {
        KeyCharacterMap.load(KeyCharacterMap.VIRTUAL_KEYBOARD).getEvents(s.toCharArray())?.forEach { inject(it) }
    }
}
