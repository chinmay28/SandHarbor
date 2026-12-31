package com.sandvault.app.core

/** One file another app shared with the vault, as the page is told of it. [size] is -1 when the sender did not say. */
data class SharedItem(val name: String, val size: Long, val mime: String)

/**
 * What another app sent to the vault through the phone's share sheet, held
 * until the page takes it or lets it go.
 *
 * The app does not upload anything itself: the page does, with everything an
 * upload there has (the folder, the clouds, the check for what is already
 * stored). So a share waits here while the page asks where it should go, and
 * is then handed over the one way a web view gives a page real files — as the
 * answer to its file picker:
 *
 * 1. [offer]: a share arrived. It replaces one still waiting; the newest is
 *    the one the person is looking at.
 * 2. [pending]: the page asks what is waiting, to show it and pick a folder.
 * 3. [arm]: the folder is picked. The page says it is about to open its file
 *    picker for this share, and has [armedForMs] to do so.
 * 4. [claim]: a file picker opened. If a share is armed and in time, its
 *    files are the answer, and the share is spent. Otherwise null: it is an
 *    ordinary picker, for the person to choose in.
 *
 * [T] is wherever a file's bytes are — a content address, in the app.
 */
class IncomingShares<T>(
    private val armedForMs: Long = 15_000,
    private val now: () -> Long,
) {
    data class Entry<T>(val item: SharedItem, val source: T)

    data class Share<T>(val id: String, val entries: List<Entry<T>>) {
        val items: List<SharedItem> get() = entries.map { it.item }
    }

    private var counter = 0
    private var waiting: Share<T>? = null
    private var armedAt: Long? = null

    /** A share arrived: its id, or null when it held nothing. */
    @Synchronized
    fun offer(entries: List<Entry<T>>): String? {
        if (entries.isEmpty()) return null
        val share = Share("s${++counter}", entries.toList())
        waiting = share
        armedAt = null
        return share.id
    }

    @Synchronized
    fun pending(): Share<T>? = waiting

    /** The page is about to open its file picker for [id]: false when that share is not the one waiting. */
    @Synchronized
    fun arm(id: String): Boolean {
        if (waiting?.id != id) return false
        armedAt = now()
        return true
    }

    /** A file picker opened: the armed share's files, once, or null for an ordinary picker. */
    @Synchronized
    fun claim(): List<T>? {
        val share = waiting ?: return null
        val at = armedAt ?: return null
        armedAt = null
        if (now() - at > armedForMs) return null
        waiting = null
        return share.entries.map { it.source }
    }

    /** The person backed out of [id]. A share that arrived since is left alone. */
    @Synchronized
    fun drop(id: String) {
        if (waiting?.id != id) return
        waiting = null
        armedAt = null
    }

    companion object {
        /**
         * Tells the page a share is waiting, for when it is already open
         * (a page that opens later asks by itself). Does nothing on a page
         * without the bridge, or one that has not asked to be told.
         */
        const val NUDGE =
            "(function(){var a=window.sandApp;if(a&&typeof a.shared==='function')a.shared()})()"
    }
}

/** Text another app shared (a link, a note), which the vault keeps as a file. */
object SharedText {
    /**
     * The file's name: the subject the sender gave, else "Shared text" and
     * [stamp] (the time, as the caller writes it), so two notes do not
     * collide. Always .txt.
     */
    fun fileName(subject: String?, stamp: String): String {
        val stem = FileNames.sanitize(subject?.lineSequence()?.firstOrNull()?.take(80), fallback = "")
            .removeSuffix(".txt")
            .trim()
        return FileNames.sanitize((stem.ifEmpty { "Shared text $stamp" }) + ".txt")
    }
}
