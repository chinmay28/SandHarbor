package com.sandvault.gallery

import android.content.Context
import android.content.SharedPreferences
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import com.sandvault.gallery.core.BackupRules
import com.sandvault.gallery.core.Ledger
import java.io.File
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * What the app remembers: which vault, its password, what to back up, and
 * what has been.
 *
 * The password is kept because a backup runs when nobody is there to type it.
 * It is stored encrypted under a key that lives in the phone's keystore and
 * never leaves it, so the preferences file on its own opens nothing.
 */
class Config(context: Context) {
    private val app = context.applicationContext
    val prefs: SharedPreferences = app.getSharedPreferences("gallery", Context.MODE_PRIVATE)
    private val ledgerFile = File(app.filesDir, "backed-up.txt")

    /** The server's origin, or null before setup. */
    var origin: String?
        get() = prefs.getString(ORIGIN, null)
        set(value) = prefs.edit().putString(ORIGIN, value).apply()

    var password: String?
        get() = prefs.getString(PASSWORD, null)?.let { runCatching { decrypt(it) }.getOrNull() }
        set(value) = prefs.edit().putString(PASSWORD, value?.let { encrypt(it) }).apply()

    val connected: Boolean get() = origin != null && password != null

    var rules: BackupRules
        get() = BackupRules(
            enabled = prefs.getBoolean(ENABLED, false),
            wifiOnly = prefs.getBoolean(WIFI, true),
            chargingOnly = prefs.getBoolean(CHARGING, false),
            videos = prefs.getBoolean(VIDEOS, true),
            folders = prefs.getStringSet(FOLDERS, emptySet())!!.toSet(),
        )
        set(value) = prefs.edit()
            .putBoolean(ENABLED, value.enabled)
            .putBoolean(WIFI, value.wifiOnly)
            .putBoolean(CHARGING, value.chargingOnly)
            .putBoolean(VIDEOS, value.videos)
            .putStringSet(FOLDERS, value.folders)
            .apply()

    /** What the last run said, for the backup screen. */
    var progress: String?
        get() = prefs.getString(PROGRESS, null)
        set(value) = prefs.edit().putString(PROGRESS, value).apply()

    var lastError: String?
        get() = prefs.getString(LAST_ERROR, null)
        set(value) = prefs.edit().putString(LAST_ERROR, value).apply()

    fun loadLedger(): Ledger =
        if (ledgerFile.exists()) Ledger.decode(ledgerFile.readText()) else Ledger()

    /** Written beside the old one and renamed over it, so a kill mid-write loses nothing. */
    fun saveLedger(ledger: Ledger) {
        val next = File(ledgerFile.path + ".new")
        next.writeText(ledger.encode())
        next.renameTo(ledgerFile)
    }

    /** Forgets the vault — and what was sent to it, which another vault does not hold. */
    fun disconnect() {
        prefs.edit().clear().apply()
        ledgerFile.delete()
    }

    private fun key(): SecretKey {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (store.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        generator.init(
            KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build(),
        )
        return generator.generateKey()
    }

    private fun encrypt(text: String): String {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val sealed = cipher.doFinal(text.toByteArray())
        return Base64.encodeToString(cipher.iv, Base64.NO_WRAP) + ":" + Base64.encodeToString(sealed, Base64.NO_WRAP)
    }

    private fun decrypt(stored: String): String {
        val (iv, sealed) = stored.split(":", limit = 2).map { Base64.decode(it, Base64.NO_WRAP) }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, iv))
        return cipher.doFinal(sealed).decodeToString()
    }

    companion object {
        private const val KEY_ALIAS = "sand-gallery-vault-password"
        private const val ORIGIN = "origin"
        private const val PASSWORD = "password"
        private const val ENABLED = "backup.enabled"
        private const val WIFI = "backup.wifi"
        private const val CHARGING = "backup.charging"
        private const val VIDEOS = "backup.videos"
        private const val FOLDERS = "backup.folders"
        const val PROGRESS = "backup.progress"
        const val LAST_ERROR = "backup.error"
    }
}
