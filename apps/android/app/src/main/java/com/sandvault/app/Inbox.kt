package com.sandvault.app

import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.SystemClock
import android.provider.OpenableColumns
import androidx.core.content.FileProvider
import androidx.core.content.IntentCompat
import com.sandvault.app.core.FileNames
import com.sandvault.app.core.IncomingShares
import com.sandvault.app.core.SharedItem
import com.sandvault.app.core.SharedText
import java.io.File
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * "SAND Vault" in another app's share sheet: what was sent, held for the
 * vault's page to upload.
 *
 * The page does the uploading, as it does for files picked in it — it asks
 * which folder, which clouds, and skips what the folder already holds. This
 * only reads what the other app sent and keeps it until the page takes it;
 * see [IncomingShares] for how it is handed over.
 *
 * Process-wide, like the server: a share must outlive the screen being
 * rebuilt for a change of settings.
 */
object Inbox {
    val shares = IncomingShares<Uri> { SystemClock.elapsedRealtime() }

    fun isShare(intent: Intent?): Boolean =
        intent?.action == Intent.ACTION_SEND || intent?.action == Intent.ACTION_SEND_MULTIPLE

    /**
     * Reads what [intent] shared and holds it for the page. Returns how many
     * files that is; 0 when it shared nothing the vault can keep.
     *
     * Asks each sender for its file's name and size, which can be slow: not
     * for the main thread.
     */
    fun accept(context: Context, intent: Intent): Int {
        val streams = when (intent.action) {
            Intent.ACTION_SEND -> listOfNotNull(IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java))
            Intent.ACTION_SEND_MULTIPLE -> IntentCompat.getParcelableArrayListExtra(intent, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
            else -> emptyList()
        }
        // Only what a sender hands over through its own provider. A file:
        // address would be read with this app's own rights, not the sender's.
        val entries = streams
            .filter { it.scheme == ContentResolver.SCHEME_CONTENT }
            .distinct()
            .map { IncomingShares.Entry(describe(context, it, intent.type), it) }
            .toMutableList()

        // A link or a note, shared as text with no file: kept as a text file.
        if (entries.isEmpty()) {
            val text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString().orEmpty()
            if (text.isNotBlank()) {
                runCatching { textFile(context, intent.getStringExtra(Intent.EXTRA_SUBJECT), text) }
                    .getOrNull()?.let { entries += it }
            }
        }
        shares.offer(entries)
        return entries.size
    }

    private fun describe(context: Context, uri: Uri, intentType: String?): SharedItem {
        var name: String? = null
        var size = -1L
        runCatching {
            context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { c ->
                if (c.moveToFirst()) {
                    c.getColumnIndex(OpenableColumns.DISPLAY_NAME).takeIf { it >= 0 && !c.isNull(it) }?.let { name = c.getString(it) }
                    c.getColumnIndex(OpenableColumns.SIZE).takeIf { it >= 0 && !c.isNull(it) }?.let { size = c.getLong(it) }
                }
            }
        }
        val mime = runCatching { context.contentResolver.getType(uri) }.getOrNull()
            ?: intentType?.takeIf { '*' !in it }
            ?: "application/octet-stream"
        return SharedItem(FileNames.sanitize(name ?: uri.lastPathSegment, fallback = "shared file"), size, mime)
    }

    /** Writes shared text where the app's FileProvider serves it from, as the page's downloads are. */
    private fun textFile(context: Context, subject: String?, text: String): IncomingShares.Entry<Uri> {
        val stamp = SimpleDateFormat("yyyy-MM-dd HH.mm.ss", Locale.US).format(Date())
        val folder = File(Sharing.dir(context), "in-${System.nanoTime()}").apply { mkdirs() }
        val file = File(folder, SharedText.fileName(subject, stamp))
        val bytes = text.toByteArray(Charsets.UTF_8)
        file.writeBytes(bytes)
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.files", file)
        return IncomingShares.Entry(SharedItem(file.name, bytes.size.toLong(), "text/plain"), uri)
    }
}
