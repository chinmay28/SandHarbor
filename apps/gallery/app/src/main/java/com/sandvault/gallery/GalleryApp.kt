package com.sandvault.gallery

import android.app.Application
import android.app.NotificationChannel
import android.app.NotificationManager
import android.view.View
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.updatePadding

class GalleryApp : Application() {
    override fun onCreate() {
        super.onCreate()
        getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(BACKUP_CHANNEL, getString(R.string.backup_channel), NotificationManager.IMPORTANCE_LOW),
        )
    }

    companion object {
        const val BACKUP_CHANNEL = "backup"
    }
}

/**
 * Keeps a screen's content out from under the status bar, the navigation bar
 * and the keyboard. Android 15 draws every app edge to edge. The insets stop
 * here, so nothing inside the view makes room for the same bars again.
 */
fun View.fitSystemBars() {
    val left = paddingLeft
    val top = paddingTop
    val right = paddingRight
    val bottom = paddingBottom
    ViewCompat.setOnApplyWindowInsetsListener(this) { view, insets ->
        val bars = insets.getInsets(
            WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout() or WindowInsetsCompat.Type.ime(),
        )
        view.updatePadding(left + bars.left, top + bars.top, right + bars.right, bottom + bars.bottom)
        // Consumed: the padding above is the whole answer. Passed on, the
        // WebView would report the same bars to its page as safe-area insets,
        // and the page would leave room for them a second time.
        WindowInsetsCompat.CONSUMED
    }
}
