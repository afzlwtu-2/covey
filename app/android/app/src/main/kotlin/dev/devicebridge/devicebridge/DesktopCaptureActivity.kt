package dev.devicebridge.devicebridge

import android.app.Activity
import android.content.Intent
import android.media.projection.MediaProjectionManager
import android.os.Bundle

/**
 * Invisible activity that asks Android for screen capture. With Root or
 * Shizuku the PROJECT_MEDIA app-op is pre-allowed and Android returns at once;
 * in Standard mode the person at the phone confirms the system dialog.
 */
class DesktopCaptureActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val mpm = getSystemService(MediaProjectionManager::class.java)
        @Suppress("DEPRECATION")
        startActivityForResult(mpm.createScreenCaptureIntent(), 1)
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        @Suppress("DEPRECATION")
        super.onActivityResult(requestCode, resultCode, data)
        if (resultCode == RESULT_OK && data != null) {
            startForegroundService(Intent(this, DesktopHostService::class.java)
                .putExtra("code", resultCode).putExtra("data", data))
        } else {
            DesktopHost.consentError = "Screen sharing was declined on the phone."
            DesktopHost.consent?.countDown()
        }
        finish()
        overridePendingTransition(0, 0)
    }
}
