// The Agent Hub credential store's Android Keystore keys: the device key kept wrapped by a hardware-backed Keystore key and handed to the agent on stdin, and the fingerprint unlock that keeps the PIN wrapped by a key only a strong biometric opens.
package com.afzaltahir.covey

import android.app.Activity
import android.content.Context
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.Build
import android.os.CancellationSignal
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import android.util.Base64
import java.io.File
import java.security.KeyStore
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

internal object HubKeystore {
    private const val DEVICE_ALIAS = "covey-hub-device-v1"
    private const val FINGER_ALIAS = "covey-hub-fingerprint-v1"

    private fun keyStore(): KeyStore = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    private fun stateDir(context: Context) = File(context.filesDir, "covey")
    private fun plainFile(context: Context) = File(stateDir(context), "hub-device.key")
    private fun wrappedFile(context: Context) = File(stateDir(context), "hub-device.key.ks")
    private fun fingerFile(context: Context) = File(stateDir(context), "hub-fingerprint.ks")

    private fun aesKey(alias: String, biometric: Boolean): SecretKey {
        (keyStore().getKey(alias, null) as? SecretKey)?.let { return it }
        val spec = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .apply {
                if (biometric) {
                    setUserAuthenticationRequired(true)
                    // A new fingerprint added to the phone ends this key: the PIN is needed again.
                    setInvalidatedByBiometricEnrollment(true)
                    if (Build.VERSION.SDK_INT >= 30) {
                        setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
                    }
                }
            }
            .build()
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").run {
            init(spec)
            generateKey()
        }
    }

    private fun seal(cipher: Cipher, plain: ByteArray): ByteArray = cipher.iv + cipher.doFinal(plain)

    private fun writeAtomic(file: File, data: ByteArray) {
        file.parentFile?.mkdirs()
        val tmp = File(file.parentFile, file.name + ".tmp")
        tmp.outputStream().use { it.write(data); it.fd.sync() }
        tmp.setReadable(false, false); tmp.setReadable(true, true)
        if (!tmp.renameTo(file)) throw IllegalStateException("could not save ${file.name}")
    }

    /**
     * The device key for the agent. The first time it wraps the old plain key file (or a new
     * random key) with the Keystore key, checks the wrapped copy opens to the same bytes and
     * only then deletes the plain file.
     */
    @Synchronized
    fun deviceKey(context: Context): ByteArray {
        val key = aesKey(DEVICE_ALIAS, biometric = false)
        val wrapped = wrappedFile(context)
        if (wrapped.isFile) {
            val box = wrapped.readBytes()
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, box, 0, 12))
            return cipher.doFinal(box, 12, box.size - 12)
        }
        val plain = plainFile(context)
        val raw = if (plain.isFile && plain.length() == 32L) plain.readBytes() else ByteArray(32).also { SecureRandom().nextBytes(it) }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, key)
        writeAtomic(wrapped, seal(cipher, raw))
        val check = deviceKey(context)
        if (!check.contentEquals(raw)) {
            wrapped.delete()
            throw IllegalStateException("the Keystore copy of the device key did not match")
        }
        if (plain.isFile) plain.delete()
        return raw
    }

    /** The agent's {"hub_device_key":"want"}: the key (base64) or why it cannot be opened. */
    fun answer(context: Context): String = try {
        val raw = deviceKey(context)
        val line = "{\"hub_device_key\":\"" + Base64.encodeToString(raw, Base64.NO_WRAP) + "\"}\n"
        raw.fill(0)
        line
    } catch (e: Exception) {
        android.util.Log.w("Covey.Hub", "device key: ${e.javaClass.simpleName}")
        "{\"hub_device_key_error\":" + org.json.JSONObject.quote(e.javaClass.simpleName + ": " + (e.message ?: "")) + "}\n"
    }

    // --- fingerprint unlock ---

    /** none, no_hardware, none_enrolled or ready. */
    fun fingerprintState(context: Context): String {
        if (Build.VERSION.SDK_INT < 30) {
            val fp = context.getSystemService(android.hardware.fingerprint.FingerprintManager::class.java)
            @Suppress("DEPRECATION")
            return when {
                fp == null || !fp.isHardwareDetected -> "no_hardware"
                !fp.hasEnrolledFingerprints() -> "none_enrolled"
                else -> "ready"
            }
        }
        val bm = context.getSystemService(BiometricManager::class.java) ?: return "no_hardware"
        return when (bm.canAuthenticate(BiometricManager.Authenticators.BIOMETRIC_STRONG)) {
            BiometricManager.BIOMETRIC_SUCCESS -> "ready"
            BiometricManager.BIOMETRIC_ERROR_NONE_ENROLLED -> "none_enrolled"
            else -> "no_hardware"
        }
    }

    fun fingerprintSaved(context: Context) = fingerFile(context).isFile

    fun forgetFingerprint(context: Context) {
        fingerFile(context).delete()
        runCatching { keyStore().deleteEntry(FINGER_ALIAS) }
    }

    private fun prompt(
        activity: Activity,
        cipher: Cipher,
        subtitle: String,
        done: (Cipher?, String?) -> Unit,
    ) {
        val builder = BiometricPrompt.Builder(activity)
            .setTitle("Open credentials")
            .setSubtitle(subtitle)
            .setNegativeButton("Use PIN", activity.mainExecutor) { _, _ -> done(null, "cancelled") }
        if (Build.VERSION.SDK_INT >= 30) builder.setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
        builder.build().authenticate(
            BiometricPrompt.CryptoObject(cipher),
            CancellationSignal(),
            activity.mainExecutor,
            object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) =
                    done(result.cryptoObject?.cipher, null)
                override fun onAuthenticationError(code: Int, message: CharSequence) =
                    done(null, if (code == BiometricPrompt.BIOMETRIC_ERROR_USER_CANCELED ||
                        code == BiometricPrompt.BIOMETRIC_ERROR_CANCELED) "cancelled" else message.toString())
            },
        )
    }

    /** Saves the PIN for fingerprint unlock after a fingerprint confirms it. */
    fun saveFingerprint(activity: Activity, pin: String, done: (String?) -> Unit) {
        try {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.ENCRYPT_MODE, aesKey(FINGER_ALIAS, biometric = true))
            prompt(activity, cipher, "Touch the sensor to unlock credentials with your fingerprint") { c, err ->
                if (c == null) return@prompt done(err)
                try {
                    writeAtomic(fingerFile(activity), seal(c, pin.toByteArray()))
                    done(null)
                } catch (e: Exception) {
                    done(e.message ?: "could not save")
                }
            }
        } catch (e: Exception) {
            forgetFingerprint(activity)
            done(e.message ?: e.javaClass.simpleName)
        }
    }

    /** The PIN after a fingerprint, or an error: cancelled, changed (a new fingerprint was added). */
    fun unlockWithFingerprint(activity: Activity, done: (String?, String?) -> Unit) {
        val file = fingerFile(activity)
        if (!file.isFile) return done(null, "not_saved")
        try {
            val box = file.readBytes()
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, aesKey(FINGER_ALIAS, biometric = true), GCMParameterSpec(128, box, 0, 12))
            prompt(activity, cipher, "Touch the sensor to open your credentials") { c, err ->
                if (c == null) return@prompt done(null, err)
                try {
                    done(String(c.doFinal(box, 12, box.size - 12)), null)
                } catch (e: Exception) {
                    done(null, e.message ?: "could not open")
                }
            }
        } catch (_: KeyPermanentlyInvalidatedException) {
            forgetFingerprint(activity)
            done(null, "changed")
        } catch (e: Exception) {
            done(null, e.message ?: e.javaClass.simpleName)
        }
    }
}
