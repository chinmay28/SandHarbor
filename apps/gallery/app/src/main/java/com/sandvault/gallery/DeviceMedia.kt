package com.sandvault.gallery

import android.content.ContentUris
import android.content.Context
import android.graphics.Bitmap
import android.net.Uri
import android.provider.MediaStore
import android.util.Size
import com.sandvault.gallery.core.MediaItem
import com.sandvault.gallery.core.MediaSource
import java.io.ByteArrayOutputStream
import java.io.InputStream

/** The pictures and films on this phone, read from Android's media index. */
class DeviceMedia(context: Context) : MediaSource {
    private val resolver = context.applicationContext.contentResolver

    override fun items(): List<MediaItem> =
        (query(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, video = false) +
            query(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, video = true))
            .sortedByDescending { it.takenMs }

    /** The phone's own albums and how many items each holds, largest first. */
    fun folders(): List<Pair<String, Int>> =
        items().groupingBy { it.folder }.eachCount().toList().sortedByDescending { it.second }

    override fun open(item: MediaItem): InputStream? =
        runCatching { resolver.openInputStream(Uri.parse(item.ref)) }.getOrNull()

    /** The vault's thumbnail is 256px on its longest side; Android makes one that size. */
    override fun thumbnail(item: MediaItem): ByteArray? = runCatching {
        val bitmap = resolver.loadThumbnail(Uri.parse(item.ref), Size(THUMB, THUMB), null)
        ByteArrayOutputStream().also { bitmap.compress(Bitmap.CompressFormat.JPEG, 80, it) }.toByteArray()
    }.getOrNull()

    private fun query(collection: Uri, video: Boolean): List<MediaItem> {
        val columns = arrayOf(
            MediaStore.MediaColumns._ID,
            MediaStore.MediaColumns.DISPLAY_NAME,
            MediaStore.MediaColumns.SIZE,
            MediaStore.MediaColumns.DATE_TAKEN,
            MediaStore.MediaColumns.DATE_MODIFIED,
            MediaStore.MediaColumns.BUCKET_DISPLAY_NAME,
        )
        val out = ArrayList<MediaItem>()
        val cursor = runCatching { resolver.query(collection, columns, null, null, null) }.getOrNull() ?: return out
        cursor.use { c ->
            val id = c.getColumnIndexOrThrow(MediaStore.MediaColumns._ID)
            val name = c.getColumnIndexOrThrow(MediaStore.MediaColumns.DISPLAY_NAME)
            val size = c.getColumnIndexOrThrow(MediaStore.MediaColumns.SIZE)
            val taken = c.getColumnIndexOrThrow(MediaStore.MediaColumns.DATE_TAKEN)
            val modified = c.getColumnIndexOrThrow(MediaStore.MediaColumns.DATE_MODIFIED)
            val bucket = c.getColumnIndexOrThrow(MediaStore.MediaColumns.BUCKET_DISPLAY_NAME)
            while (c.moveToNext()) {
                // DATE_TAKEN is the camera's own word and is missing from a
                // screenshot or a download; DATE_MODIFIED is in seconds.
                val at = c.getLong(taken).takeIf { it > 0 } ?: (c.getLong(modified) * 1000)
                out += MediaItem(
                    ref = ContentUris.withAppendedId(collection, c.getLong(id)).toString(),
                    name = c.getString(name).orEmpty(),
                    size = c.getLong(size),
                    takenMs = at,
                    folder = c.getString(bucket).orEmpty(),
                    video = video,
                )
            }
        }
        return out
    }

    companion object {
        private const val THUMB = 256
    }
}
