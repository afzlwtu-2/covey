package dev.devicebridge.devicebridge

import android.accessibilityservice.AccessibilityService
import android.accessibilityservice.GestureDescription
import android.graphics.Path
import android.os.Bundle
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo

/**
 * Opt-in remote desktop control for phones without Root or Shizuku. It only
 * acts while someone controls this phone through DeviceBridge: taps and
 * swipes become gestures, Back/Home/Recents become global actions, and text
 * is appended to the focused input field (the only window content it reads).
 * It ignores accessibility events and sends nothing anywhere.
 */
class DesktopAccessibilityService : AccessibilityService() {
    companion object {
        @Volatile var instance: DesktopAccessibilityService? = null
    }

    override fun onServiceConnected() { instance = this }
    override fun onUnbind(intent: android.content.Intent?): Boolean { instance = null; return super.onUnbind(intent) }
    override fun onAccessibilityEvent(event: AccessibilityEvent?) {}
    override fun onInterrupt() {}

    fun gesture(points: List<FloatArray>, durationMs: Long) {
        if (points.isEmpty()) return
        val path = Path().apply {
            moveTo(points[0][0], points[0][1])
            for (p in points.drop(1)) lineTo(p[0], p[1])
        }
        val stroke = GestureDescription.StrokeDescription(path, 0, durationMs.coerceIn(1, 59_000))
        val ok = dispatchGesture(GestureDescription.Builder().addStroke(stroke).build(), object : GestureResultCallback() {
            override fun onCancelled(gestureDescription: GestureDescription?) {
                android.util.Log.i("DeviceBridge.DesktopHost", "gesture cancelled")
            }
        }, null)
        if (!ok) android.util.Log.w("DeviceBridge.DesktopHost", "gesture rejected")
    }

    fun action(code: Int) {
        val global = when (code) {
            1 -> GLOBAL_ACTION_BACK
            2 -> GLOBAL_ACTION_HOME
            3 -> GLOBAL_ACTION_RECENTS
            4 -> GLOBAL_ACTION_POWER_DIALOG
            7 -> GLOBAL_ACTION_NOTIFICATIONS
            else -> return
        }
        performGlobalAction(global)
    }

    fun typeText(text: String) {
        val node = rootInActiveWindow?.findFocus(AccessibilityNodeInfo.FOCUS_INPUT) ?: return
        val current = node.text?.toString().orEmpty()
        node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, Bundle().apply {
            putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, current + text)
        })
    }
}
